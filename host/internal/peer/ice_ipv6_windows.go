//go:build windows

package peer

import (
	"net"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const ipSuffixOriginRandom = 5 // IpSuffixOriginRandom (RFC 4941 temporary/privacy IPv6 address)

// TempIPv6Set returns RFC 4941 temporary/privacy IPv6 addresses reported by Windows.
func TempIPv6Set() map[string]bool {
	return detectTemporaryIPv6Set()
}

// detectTemporaryIPv6Set returns a set of IPv6 address strings that Windows marks as
// RFC 4941 temporary/privacy addresses (SuffixOrigin == IpSuffixOriginRandom).
func detectTemporaryIPv6Set() map[string]bool {
	out := make(map[string]bool)
	size := uint32(16 * 1024)
	var buf []byte
	for i := 0; i < 3; i++ {
		buf = make([]byte, size)
		err := windows.GetAdaptersAddresses(
			windows.AF_INET6,
			windows.GAA_FLAG_INCLUDE_PREFIX,
			0,
			(*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])),
			&size,
		)
		if err == nil {
			break
		}
		if err != windows.ERROR_BUFFER_OVERFLOW {
			return out
		}
	}
	if len(buf) == 0 {
		return out
	}

	for aa := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])); aa != nil; aa = aa.Next {
		for ua := aa.FirstUnicastAddress; ua != nil; ua = ua.Next {
			if ua.SuffixOrigin != ipSuffixOriginRandom || ua.Address.Sockaddr == nil {
				continue
			}
			sa, err := ua.Address.Sockaddr.Sockaddr()
			if err != nil {
				continue
			}
			if sa6, ok := sa.(*syscall.SockaddrInet6); ok {
				ip := net.IP(sa6.Addr[:])
				out[ip.String()] = true
			}
		}
	}
	return out
}
