package netmap

import (
	"net"
	"testing"
)

func TestIsPublicIPv4(t *testing.T) {
	cases := []struct {
		ip   string
		want bool
	}{
		{"116.108.185.34", true},
		{"8.8.8.8", true},
		{"10.0.0.1", false},
		{"172.16.5.4", false},
		{"172.31.255.254", false},
		{"172.32.0.1", true},
		{"192.168.1.10", false},
		{"100.64.0.1", false},
		{"100.127.255.254", false},
		{"100.128.0.1", true},
		{"127.0.0.1", false},
		{"169.254.1.1", false},
		{"2001:4860:4860::8888", false},
	}
	for _, tc := range cases {
		got := IsPublicIPv4(net.ParseIP(tc.ip))
		if got != tc.want {
			t.Errorf("IsPublicIPv4(%s) = %v, want %v", tc.ip, got, tc.want)
		}
	}
}
