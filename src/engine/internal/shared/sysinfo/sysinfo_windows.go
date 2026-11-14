//go:build windows

package sysinfo

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	kernel32           = windows.NewLazySystemDLL("kernel32.dll")
	procGetSystemTimes = kernel32.NewProc("GetSystemTimes")
	procGlobalMemStat  = kernel32.NewProc("GlobalMemoryStatusEx")
	procGetSystemInfo  = kernel32.NewProc("GetSystemInfo")
)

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

type systemInfo struct {
	ProcessorArchitecture     uint16
	Reserved                  uint16
	PageSize                  uint32
	MinimumApplicationAddress uintptr
	MaximumApplicationAddress uintptr
	ActiveProcessorMask       uintptr
	NumberOfProcessors        uint32
	ProcessorType             uint32
	AllocationGranularity     uint32
	ProcessorLevel            uint16
	ProcessorRevision         uint16
}

// cpuUsageSamples CPU 占用采样次数(取中位数);每次约 300ms。
const cpuUsageSamples = 3

// gpuUsageSamples GPU SM/编码占用采样次数(取中位数,抗单帧 prefill 峰值)。
const gpuUsageSamples = 3

// Collect 尽力采集硬件快照:单项失败置零值,外部命令限时 2s,不阻断任务启动。
// CPU 占用采 cpuUsageSamples 次:首次值作 CPUUsage(展示用),中位数作 CPUUsageAvg
// (服务端并发决策用,抗杀毒扫描/解压之类的瞬时峰值)。GPU 同理采 gpuUsageSamples 次:
// 首次 SM 作 GPUUsage(展示),中位数作 GPUUsageAvg(百分比调度用),编码占用取中位数,
// 显存取末次(相对平稳)。无 NVIDIA 工具时回退 WMI 取名称,利用率/显存置零。
func Collect(ctx context.Context) Metrics {
	m := Metrics{CPUModel: cpuModel(), CPUThreads: cpuThreads()}
	samples := make([]float64, 0, cpuUsageSamples)
	for i := 0; i < cpuUsageSamples; i++ {
		samples = append(samples, cpuUsage())
	}
	m.CPUUsage = samples[0]
	m.CPUUsageAvg = median(samples)
	free, total := memory()
	m.MemFreeMB, m.MemTotalMB = free, total
	gpuSamples := make([]gpuSample, 0, gpuUsageSamples)
	for i := 0; i < gpuUsageSamples; i++ {
		if s, ok := gpu(ctx); ok {
			gpuSamples = append(gpuSamples, s)
		}
	}
	if len(gpuSamples) == 0 {
		m.GPUModel = gpuNameFallback(ctx)
		return m
	}
	m.GPUModel = gpuSamples[0].name
	sm := make([]float64, len(gpuSamples))
	enc := make([]float64, len(gpuSamples))
	for i, s := range gpuSamples {
		sm[i], enc[i] = s.sm, s.encoder
	}
	m.GPUUsage = gpuSamples[0].sm
	m.GPUUsageAvg = median(sm)
	m.GPUEncoderUsage = median(enc)
	last := gpuSamples[len(gpuSamples)-1]
	m.VRAMUsedMB, m.VRAMTotalMB = last.vramUsedMB, last.vramTotalMB
	return m
}

func cpuModel() string {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `HARDWARE\DESCRIPTION\System\CentralProcessor\0`, registry.READ)
	if err != nil {
		return ""
	}
	defer k.Close()
	name, _, err := k.GetStringValue("ProcessorNameString")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(name)
}

func cpuThreads() int {
	var si systemInfo
	procGetSystemInfo.Call(uintptr(unsafe.Pointer(&si)))
	return int(si.NumberOfProcessors)
}

// cpuUsage 两次采样系统时间差(300ms),扣除空闲得整体占用百分比。
func cpuUsage() float64 {
	var i0, k0, u0, i1, k1, u1 windows.Filetime
	if r, _, _ := procGetSystemTimes.Call(
		uintptr(unsafe.Pointer(&i0)), uintptr(unsafe.Pointer(&k0)), uintptr(unsafe.Pointer(&u0))); r == 0 {
		return 0
	}
	time.Sleep(300 * time.Millisecond)
	if r, _, _ := procGetSystemTimes.Call(
		uintptr(unsafe.Pointer(&i1)), uintptr(unsafe.Pointer(&k1)), uintptr(unsafe.Pointer(&u1))); r == 0 {
		return 0
	}
	idle := float64(i1.Nanoseconds() - i0.Nanoseconds())
	total := float64(k1.Nanoseconds()-k0.Nanoseconds()) + float64(u1.Nanoseconds()-u0.Nanoseconds())
	if total <= 0 {
		return 0
	}
	busy := (total - idle) / total * 100
	if busy < 0 {
		busy = 0
	}
	if busy > 100 {
		busy = 100
	}
	return busy
}

// CPUUsageOnce 单次采样机器整体 CPU 占用(约 300ms):运行期"CPU 是否闲置"
// 判定用(GPU 编码槽满时决定本版是否改 CPU 软编辅助),不走 Collect 的多采样
// 与 GPU 查询,避免在出片热路径上引入秒级停顿与外部命令。
func CPUUsageOnce() float64 {
	return cpuUsage()
}

func memory() (freeMB, totalMB int64) {
	var msx memoryStatusEx
	msx.Length = uint32(unsafe.Sizeof(msx))
	if r, _, _ := procGlobalMemStat.Call(uintptr(unsafe.Pointer(&msx))); r == 0 {
		return 0, 0
	}
	return int64(msx.AvailPhys / 1024 / 1024), int64(msx.TotalPhys / 1024 / 1024)
}

// gpuSample 单次 nvidia-smi 查询结果。
type gpuSample struct {
	name                   string
	sm, encoder            float64
	vramUsedMB, vramTotalMB int64
}

// gpu 单次 nvidia-smi 查询(名称+SM+编码占用+显存);无 NVIDIA 工具或查询失败返回 ok=false。
// NVENC 编码引擎(utilization.encoder)与 SM(utilization.gpu)分离:编码走独立 ASIC,
// 百分比调度据此区分"算力饱和需退避 OpenCL"与"编码饱和"。
func gpu(ctx context.Context) (gpuSample, bool) {
	c, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	path, err := exec.LookPath("nvidia-smi")
	if err != nil {
		return gpuSample{}, false
	}
	out, err := exec.CommandContext(c, path,
		"--query-gpu=name,utilization.gpu,utilization.encoder,memory.used,memory.total",
		"--format=csv,noheader,nounits").Output()
	if err != nil {
		return gpuSample{}, false
	}
	line := strings.TrimSpace(strings.Split(string(out), "\n")[0])
	return parseGPUSample(line)
}

// parseGPUSample 解析 nvidia-smi CSV 行 "<name>, <sm>, <encoder>, <usedMiB>, <totalMiB>"。
// 名称可能含逗号,故从右侧取 4 个数值字段、其余拼回名称。驱动不支持的项报 "[N/A]"
// 或 "[Not Supported]",按 0 处理(未探测),不让整行解析失败。
func parseGPUSample(line string) (gpuSample, bool) {
	parts := strings.Split(line, ",")
	if len(parts) < 5 {
		return gpuSample{}, false
	}
	name := strings.TrimSpace(strings.Join(parts[:len(parts)-4], ","))
	if name == "" {
		return gpuSample{}, false
	}
	num := parts[len(parts)-4:]
	return gpuSample{
		name:       name,
		sm:         parseGPUFloat(num[0]),
		encoder:    parseGPUFloat(num[1]),
		vramUsedMB: parseGPUInt(num[2]),
		vramTotalMB: parseGPUInt(num[3]),
	}, true
}

func parseGPUFloat(s string) float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return 0
	}
	return v
}

func parseGPUInt(s string) int64 {
	v, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return 0
	}
	return v
}

// gpuNameFallback 无 NVIDIA 工具时列全部显卡再择优:装了向日葵/GameViewer 等远程工具的
// 机器上,第一个适配器常是虚拟显示器驱动(OrayIddDriver / GameViewer Virtual Display Adapter),
// 取它会让服务端型号表匹配不到真实显卡,按最低档派并发,白白压死吞吐。
func gpuNameFallback(ctx context.Context) string {
	c, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(c, "powershell", "-NoProfile", "-Command",
		"Get-CimInstance Win32_VideoController | ForEach-Object { $_.Name }").Output()
	if err != nil {
		return ""
	}
	return pickRealGPU(strings.Split(string(out), "\n"))
}

// GPUStatOnce 运行期单次 GPU 快照(SM/编码占用/显存),供百分比驱动调度做反馈:
// SM 退避判定与 VRAM 硬护栏。不走 Collect 的多采样,避免出片热路径秒级停顿。
// OK=false 表示无 NVIDIA 工具/查询失败,调用方应视为"未探测"而非"占用为零"。
func GPUStatOnce() GPUStat {
	s, ok := gpu(context.Background())
	if !ok {
		return GPUStat{}
	}
	return GPUStat{
		SMUsage: s.sm, EncoderUsage: s.encoder,
		VRAMUsedMB: s.vramUsedMB, VRAMTotalMB: s.vramTotalMB, OK: true,
	}
}
