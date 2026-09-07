//go:build windows

package ffmpeg

import (
	"math"
	"os"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	pdhFmtDouble = 0x00000200
	pdhMoreData  = 0x800007D2
)

var (
	pdh                      = windows.NewLazySystemDLL("pdh.dll")
	procPdhOpenQuery         = pdh.NewProc("PdhOpenQueryW")
	procPdhAddEnglishCounter = pdh.NewProc("PdhAddEnglishCounterW")
	procPdhCollectQueryData  = pdh.NewProc("PdhCollectQueryData")
	procPdhGetFormattedArray = pdh.NewProc("PdhGetFormattedCounterArrayW")
	procPdhCloseQuery        = pdh.NewProc("PdhCloseQuery")
)

type ResourceUsage struct {
	CPU       float64
	GPU       float64
	Processes int
}

type processCPUState struct {
	ticks uint64
}

type resourceSampler struct {
	last       time.Time
	cpu        map[uint32]processCPUState
	gpuQuery   windows.Handle
	gpuCounter windows.Handle
}

type pdhDoubleValue struct {
	Status uint32
	_      uint32
	Value  float64
}

type pdhDoubleItem struct {
	Name  *uint16
	Value pdhDoubleValue
}

func newResourceSampler() *resourceSampler {
	s := &resourceSampler{cpu: map[uint32]processCPUState{}}
	var query windows.Handle
	if r, _, _ := procPdhOpenQuery.Call(0, 0, uintptr(unsafe.Pointer(&query))); r == 0 {
		path, _ := windows.UTF16PtrFromString(`\GPU Engine(*)\Utilization Percentage`)
		var counter windows.Handle
		if r, _, _ := procPdhAddEnglishCounter.Call(uintptr(query), uintptr(unsafe.Pointer(path)), 0, uintptr(unsafe.Pointer(&counter))); r == 0 {
			s.gpuQuery, s.gpuCounter = query, counter
			procPdhCollectQueryData.Call(uintptr(query))
		} else {
			procPdhCloseQuery.Call(uintptr(query))
		}
	}
	return s
}

func (r *Runner) ResourceUsage() ResourceUsage {
	r.usageMu.Lock()
	defer r.usageMu.Unlock()
	if r.usage == nil {
		r.usage = newResourceSampler()
	}
	return r.usage.sample()
}

func (s *resourceSampler) sample() ResourceUsage {
	now := time.Now()
	pids := ffmpegChildPIDs(uint32(os.Getpid()))
	usage := ResourceUsage{Processes: len(pids)}
	if len(pids) == 0 {
		s.cpu = map[uint32]processCPUState{}
		s.last = now
		return usage
	}

	current := make(map[uint32]processCPUState, len(pids))
	var delta uint64
	for pid := range pids {
		ticks, ok := processCPUTicks(pid)
		if !ok {
			continue
		}
		current[pid] = processCPUState{ticks: ticks}
		if prev, exists := s.cpu[pid]; exists && ticks >= prev.ticks {
			delta += ticks - prev.ticks
		}
	}
	if !s.last.IsZero() {
		wall100ns := float64(now.Sub(s.last).Nanoseconds()) / 100
		if wall100ns > 0 {
			usage.CPU = float64(delta) / wall100ns / float64(runtime.NumCPU()) * 100
		}
	}
	s.cpu, s.last = current, now
	usage.GPU = s.gpuUsage(pids)
	usage.CPU = clampPercent(usage.CPU)
	usage.GPU = clampPercent(usage.GPU)
	return usage
}

func ffmpegChildPIDs(parent uint32) map[uint32]bool {
	result := map[uint32]bool{}
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return result
	}
	defer windows.CloseHandle(snapshot)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if windows.Process32First(snapshot, &entry) != nil {
		return result
	}
	for {
		name := strings.ToLower(windows.UTF16ToString(entry.ExeFile[:]))
		if entry.ParentProcessID == parent && (name == "ffmpeg.exe" || name == "ffprobe.exe") {
			result[entry.ProcessID] = true
		}
		if windows.Process32Next(snapshot, &entry) != nil {
			break
		}
	}
	return result
}

func processCPUTicks(pid uint32) (uint64, bool) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0, false
	}
	defer windows.CloseHandle(h)
	var created, exited, kernel, user windows.Filetime
	if windows.GetProcessTimes(h, &created, &exited, &kernel, &user) != nil {
		return 0, false
	}
	return filetimeTicks(kernel) + filetimeTicks(user), true
}

func filetimeTicks(v windows.Filetime) uint64 {
	return uint64(v.HighDateTime)<<32 | uint64(v.LowDateTime)
}

func (s *resourceSampler) gpuUsage(pids map[uint32]bool) float64 {
	if s.gpuQuery == 0 || s.gpuCounter == 0 {
		return 0
	}
	if r, _, _ := procPdhCollectQueryData.Call(uintptr(s.gpuQuery)); r != 0 {
		return 0
	}
	var size, count uint32
	r, _, _ := procPdhGetFormattedArray.Call(uintptr(s.gpuCounter), pdhFmtDouble, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)), 0)
	if uint32(r) != pdhMoreData || size == 0 {
		return 0
	}
	buf := make([]byte, size)
	r, _, _ = procPdhGetFormattedArray.Call(uintptr(s.gpuCounter), pdhFmtDouble, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)), uintptr(unsafe.Pointer(&buf[0])))
	if r != 0 || count == 0 {
		return 0
	}
	items := unsafe.Slice((*pdhDoubleItem)(unsafe.Pointer(&buf[0])), count)
	var total float64
	for _, item := range items {
		if item.Name == nil || item.Value.Status != 0 {
			continue
		}
		name := strings.ToLower(windows.UTF16PtrToString(item.Name))
		for pid := range pids {
			if strings.Contains(name, "pid_"+itoaPID(pid)+"_") {
				total += item.Value.Value
				break
			}
		}
	}
	return total
}

func itoaPID(v uint32) string {
	if v == 0 {
		return "0"
	}
	var b [10]byte
	i := len(b)
	for v > 0 {
		i--
		b[i] = byte('0' + v%10)
		v /= 10
	}
	return string(b[i:])
}

func clampPercent(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}
