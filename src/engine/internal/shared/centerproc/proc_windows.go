//go:build windows

package centerproc

import (
	"encoding/binary"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// var 而非 const:测试以测试二进制镜像名替换,复用真实判活/端口链路。
var centerImageName = "fengshen-model-center.exe"

// processAlive 判活:退出码 STILL_ACTIVE 才算活,OpenProcess 失败视为死。
func processAlive(pid int) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == 259
}

// centerImage 核验 pid 镜像名,防 OS 复用 pid 后把无关进程当中心。
func centerImage(pid int) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var buf [windows.MAX_PATH]uint16
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil {
		return false
	}
	return strings.EqualFold(filepath.Base(windows.UTF16ToString(buf[:size])), centerImageName)
}

var procGetExtendedTcpTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

type tcpListener struct {
	port int
	pid  int
}

// tcpListeners 读 IPv4 OWNER_PID_LISTENER 表(MIB_TCPROW_OWNER_PID 24 字节/行)。
func tcpListeners() []tcpListener {
	const afInet = 2
	const ownerPidListener = 3
	var size uint32
	procGetExtendedTcpTable.Call(0, uintptr(unsafe.Pointer(&size)), 0, afInet, ownerPidListener, 0)
	if size == 0 {
		return nil
	}
	buf := make([]byte, size)
	if r, _, _ := procGetExtendedTcpTable.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0, afInet, ownerPidListener, 0); r != 0 {
		return nil
	}
	n := binary.LittleEndian.Uint32(buf[:4])
	var out []tcpListener
	for i := uint32(0); i < n; i++ {
		row := buf[4+i*24 : 4+(i+1)*24]
		// dwLocalPort 低 16 位为网络字节序
		out = append(out, tcpListener{
			port: int(row[8])<<8 | int(row[9]),
			pid:  int(binary.LittleEndian.Uint32(row[20:24])),
		})
	}
	return out
}

func ownsPort(pid, port int) bool {
	for _, l := range tcpListeners() {
		if l.pid == pid && l.port == port {
			return true
		}
	}
	return false
}

func portOwner(port int) (int, bool) {
	for _, l := range tcpListeners() {
		if l.port == port {
			return l.pid, true
		}
	}
	return 0, false
}