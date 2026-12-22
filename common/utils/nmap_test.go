package utils

import (
	"encoding/xml"
	"testing"
)

func TestNmapRunUnmarshalAddress(t *testing.T) {
	tests := []struct {
		name         string
		xmlInput     string
		wantAddr     string
		wantAddrType string
		wantPort     int
	}{
		{
			name: "ipv4_and_mac",
			xmlInput: `<?xml version="1.0" encoding="UTF-8"?>
<nmaprun>
  <host>
    <address addr="192.168.1.10" addrtype="ipv4"/>
    <address addr="AA:BB:CC:DD:EE:FF" addrtype="mac" vendor="Example"/>
    <ports>
      <port protocol="tcp" portid="11434">
        <state state="open"/>
      </port>
    </ports>
  </host>
</nmaprun>`,
			wantAddr:     "192.168.1.10",
			wantAddrType: "ipv4",
			wantPort:     11434,
		},
		{
			name: "ipv6_and_mac",
			xmlInput: `<?xml version="1.0" encoding="UTF-8"?>
<nmaprun>
  <host>
    <address addr="fe80::1" addrtype="ipv6"/>
    <address addr="AA:BB:CC:DD:EE:FF" addrtype="mac"/>
    <ports>
      <port protocol="tcp" portid="8080">
        <state state="open"/>
      </port>
    </ports>
  </host>
</nmaprun>`,
			wantAddr:     "fe80::1",
			wantAddrType: "ipv6",
			wantPort:     8080,
		},
		{
			name: "ipv4_only",
			xmlInput: `<?xml version="1.0" encoding="UTF-8"?>
<nmaprun>
  <host>
    <address addr="10.0.0.5" addrtype="ipv4"/>
    <ports>
      <port protocol="tcp" portid="1337">
        <state state="open"/>
      </port>
    </ports>
  </host>
</nmaprun>`,
			wantAddr:     "10.0.0.5",
			wantAddrType: "ipv4",
			wantPort:     1337,
		},
		{
			name: "mac_before_ipv4",
			xmlInput: `<?xml version="1.0" encoding="UTF-8"?>
<nmaprun>
  <host>
    <address addr="AA:BB:CC:DD:EE:FF" addrtype="mac"/>
    <address addr="192.168.1.20" addrtype="ipv4"/>
    <ports>
      <port protocol="tcp" portid="7000">
        <state state="open"/>
      </port>
    </ports>
  </host>
</nmaprun>`,
			wantAddr:     "192.168.1.20",
			wantAddrType: "ipv4",
			wantPort:     7000,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var result NmapRun
			if err := xml.Unmarshal([]byte(tc.xmlInput), &result); err != nil {
				t.Fatalf("xml.Unmarshal failed: %v", err)
			}
			if len(result.Hosts) != 1 {
				t.Fatalf("got %d hosts, want 1", len(result.Hosts))
			}
			host := result.Hosts[0]
			if host.Address.Addr != tc.wantAddr || host.Address.AddrType != tc.wantAddrType {
				t.Errorf("host.Address = {%q %q}, want {%q %q}",
					host.Address.Addr, host.Address.AddrType, tc.wantAddr, tc.wantAddrType)
			}
			if len(host.Ports.PortList) != 1 || host.Ports.PortList[0].PortID != tc.wantPort {
				t.Errorf("host.Ports = %+v, want port %d", host.Ports.PortList, tc.wantPort)
			}
		})
	}
}
