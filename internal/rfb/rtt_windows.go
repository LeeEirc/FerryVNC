package rfb

import (
	"encoding/binary"
	"time"

	"golang.org/x/sys/windows"
)

func socketRTT(fd uintptr) time.Duration {
	const sioTCPInfo = windows.IOC_INOUT | windows.IOC_VENDOR | 39
	var version [4]byte
	var info [88]byte // TCP_INFO_v0
	var n uint32
	err := windows.WSAIoctl(windows.Handle(fd), sioTCPInfo,
		&version[0], uint32(len(version)), &info[0], uint32(len(info)), &n, nil, 0)
	if err != nil {
		return 0
	}
	return tcpInfoRTT(&info, n)
}

func tcpInfoRTT(info *[88]byte, n uint32) time.Duration {
	// Some Windows builds fill TCP_INFO_v0 but report zero bytes on
	// success. The buffer is zero-initialized, so missing RTT stays zero.
	if n != 0 && (n < 24 || n > uint32(len(info))) {
		return 0
	}
	return time.Duration(binary.LittleEndian.Uint32(info[20:24])) * time.Microsecond
}
