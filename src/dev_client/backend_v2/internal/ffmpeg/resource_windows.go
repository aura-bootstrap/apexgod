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
	psapi                    = windows.NewLazySystemDLL("psapi.dll")
	procGetProcessMemoryInfo = psapi.NewProc("GetProcessMemoryInfo")
	kernel32                 = windows.NewLazySystemDLL("kernel32.dll")
	procGlobalMemoryStatusEx = kernel32.NewProc("GlobalMemoryStatusEx")
)

type ResourceUsage struct {
	CPU       float64
	GPU       float64
	Memory    float64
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

type processMemoryCounters struct {
	Size                       uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
}

type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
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
	self := uint32(os.Getpid())
	children := descendantPIDs(self)
	// 三项口径统一:引擎自身 + 进程树全部后代子进程(Processes 仍只报后代进程数)
	pids := withSelf(children, self)
	usage := ResourceUsage{Processes: len(children)}
	usage.Memory = memoryUsagePercent(pids, totalPhysicalMemoryBytes(), processWorkingSetBytes)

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

// descendantPIDs 引擎进程树的全部后代子进程(不限层级与进程名,一次快照 BFS)。
// 引擎只起 ffmpeg/ffprobe,但按进程树口径统计,后代再拉起的进程也计入。
func descendantPIDs(root uint32) map[uint32]bool {
	result := map[uint32]bool{}
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return result
	}
	defer windows.CloseHandle(snapshot)
	childrenOf := map[uint32][]uint32{}
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if windows.Process32First(snapshot, &entry) != nil {
		return result
	}
	for {
		childrenOf[entry.ParentProcessID] = append(childrenOf[entry.ParentProcessID], entry.ProcessID)
		if windows.Process32Next(snapshot, &entry) != nil {
			break
		}
	}
	queue := []uint32{root}
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		for _, child := range childrenOf[pid] {
			if !result[child] {
				result[child] = true
				queue = append(queue, child)
			}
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

func processWorkingSetBytes(pid uint32) (uint64, bool) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION|windows.PROCESS_VM_READ, false, pid)
	if err != nil {
		return 0, false
	}
	defer windows.CloseHandle(h)
	var counters processMemoryCounters
	counters.Size = uint32(unsafe.Sizeof(counters))
	if r, _, _ := procGetProcessMemoryInfo.Call(
		uintptr(h), uintptr(unsafe.Pointer(&counters)), uintptr(counters.Size)); r == 0 {
		return 0, false
	}
	return uint64(counters.WorkingSetSize), true
}

func totalPhysicalMemoryBytes() uint64 {
	var status memoryStatusEx
	status.Length = uint32(unsafe.Sizeof(status))
	if r, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&status))); r == 0 {
		return 0
	}
	return status.TotalPhys
}

// withSelf 子任务进程集合并入引擎自身 PID(不改动入参)。
func withSelf(pids map[uint32]bool, self uint32) map[uint32]bool {
	all := make(map[uint32]bool, len(pids)+1)
	for pid := range pids {
		all[pid] = true
	}
	all[self] = true
	return all
}

func memoryUsagePercent(pids map[uint32]bool, totalPhysical uint64, read func(uint32) (uint64, bool)) float64 {
	if totalPhysical == 0 {
		return 0
	}
	var workingSet uint64
	for pid := range pids {
		if bytes, ok := read(pid); ok {
			workingSet += bytes
		}
	}
	return clampPercent(float64(workingSet) / float64(totalPhysical) * 100)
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
