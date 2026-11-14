//go:build windows

// Package sysusage 整机资源占用采样(CPU/GPU/MEM),与任务管理器口径一致:
// CPU 用 GetSystemTimes 差值,GPU 取最忙物理引擎(PDH),MEM 用 GlobalMemoryStatusEx。
// 三端状态栏共用此采样器,保证同一台机器上数值一致。
package sysusage

import (
	"math"
	"os"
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
	kernel32                 = windows.NewLazySystemDLL("kernel32.dll")
	procGlobalMemoryStatusEx = kernel32.NewProc("GlobalMemoryStatusEx")
	procGetSystemTimes       = kernel32.NewProc("GetSystemTimes")
)

// Usage 为整机平均值;Processes 仅保留调用进程后代计数供旧接口兼容。
type Usage struct {
	CPU       float64
	GPU       float64
	Memory    float64
	Processes int
}

// Sampler 跨次采样保留 CPU 时间差与 GPU PDH 句柄,须长驻复用(每次采样间隔约 1s)。
type Sampler struct {
	last       time.Time
	idleTicks  uint64
	totalTicks uint64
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

// New 打开 GPU Engine PDH 查询并预采一次;失败时 GPU 项恒 0,不阻断 CPU/MEM。
func New() *Sampler {
	s := &Sampler{}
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

func (s *Sampler) Sample() Usage {
	usage := Usage{Processes: len(DescendantPIDs(uint32(os.Getpid())))}
	usage.CPU = s.systemCPUUsage()
	usage.GPU = s.gpuUsage()
	usage.Memory = systemMemoryUsage()
	return usage
}

func (s *Sampler) systemCPUUsage() float64 {
	var idle, kernel, user windows.Filetime
	if r, _, _ := procGetSystemTimes.Call(
		uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&kernel)), uintptr(unsafe.Pointer(&user))); r == 0 {
		return 0
	}
	idleTicks := filetimeTicks(idle)
	totalTicks := filetimeTicks(kernel) + filetimeTicks(user)
	if s.last.IsZero() {
		s.idleTicks, s.totalTicks, s.last = idleTicks, totalTicks, time.Now()
		return 0
	}
	if totalTicks <= s.totalTicks || idleTicks < s.idleTicks {
		s.idleTicks, s.totalTicks, s.last = idleTicks, totalTicks, time.Now()
		return 0
	}
	totalDelta := totalTicks - s.totalTicks
	idleDelta := idleTicks - s.idleTicks
	s.idleTicks, s.totalTicks, s.last = idleTicks, totalTicks, time.Now()
	return clampPercent(float64(totalDelta-idleDelta) / float64(totalDelta) * 100)
}

func filetimeTicks(v windows.Filetime) uint64 {
	return uint64(v.HighDateTime)<<32 | uint64(v.LowDateTime)
}

func systemMemoryUsage() float64 {
	var status memoryStatusEx
	status.Length = uint32(unsafe.Sizeof(status))
	if r, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&status))); r == 0 {
		return 0
	}
	return clampPercent(float64(status.MemoryLoad))
}

// DescendantPIDs 调用进程树的全部后代子进程(不限层级与进程名,一次快照 BFS)。
// 引擎只起 ffmpeg/ffprobe,但按进程树口径统计,后代再拉起的进程也计入。
func DescendantPIDs(root uint32) map[uint32]bool {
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

func (s *Sampler) gpuUsage() float64 {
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
	samples := make([]gpuEngineSample, 0, count)
	for _, item := range items {
		if item.Value.Status != 0 || item.Name == nil {
			continue
		}
		samples = append(samples, gpuEngineSample{name: windows.UTF16PtrToString(item.Name), value: item.Value.Value})
	}
	return gpuBusiestEngine(samples)
}

type gpuEngineSample struct {
	name  string
	value float64
}

// gpuBusiestEngine 先按物理引擎聚合各进程的占用,再取最忙引擎的百分比。
// 3D/Copy/VideoDecode/VideoEncode 是并行分时计账的,直接跨引擎求和会虚高
// (实测空闲时 3D 17% + VideoEncode 56% 就被显示成 73%),出片时更会恒 100%;
// 任务管理器的整体 GPU 口径也是最忙引擎。
func gpuBusiestEngine(samples []gpuEngineSample) float64 {
	byEngine := map[string]float64{}
	var unkeyed float64
	for _, s := range samples {
		if key, ok := gpuEngineKey(s.name); ok {
			byEngine[key] += s.value
			continue
		}
		unkeyed += s.value
	}
	best := unkeyed
	for _, v := range byEngine {
		if v > best {
			best = v
		}
	}
	return clampPercent(best)
}

// gpuEngineKey 去掉实例名里的进程前缀得到物理引擎键,例如
// pid_1234_luid_0x00000000_0x0000f00c_phys_0_eng_0_engtype_3d
// → luid_0x00000000_0x0000f00c_phys_0_eng_0_engtype_3d。
func gpuEngineKey(name string) (string, bool) {
	const prefix = "pid_"
	if !strings.HasPrefix(name, prefix) {
		return "", false
	}
	rest := name[len(prefix):]
	i := strings.IndexByte(rest, '_')
	if i <= 0 || i == len(rest)-1 {
		return "", false
	}
	return rest[i+1:], true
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