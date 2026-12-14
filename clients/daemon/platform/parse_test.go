package platform

import "testing"

const englishNetsh = `Interface name : Wi-Fi
    Description                    : Intel(R) Wireless-AC 9560
    GUID                           : 1f2e3d4c-5b6a-7988-9a0b-1c2d3e4f5061
    Physical address               : a4:c3:b2:11:22:33
    State                          : connected
    SSID                           : HomeNet
    BSSID                          : 00:11:22:33:44:55
    Network type                   : Infrastructure
    Radio type                     : 802.11ac
    Authentication                 : WPA2-Personal
    Cipher                         : AES-CCMP
    Connection mode                : Auto Connect
    Channel                        : 44
    Receive rate (Mbps)            : 866
    Transmit rate (Mbps)           : 866
    Signal                         : 99%
`

const chineseNetsh = `接口名称 : Wi-Fi
    描述                         : Intel(R) Wireless-AC 9560
    GUID                         : 1f2e3d4c-5b6a-7988-9a0b-1c2d3e4f5061
    物理地址                      : a4:c3:b2:11:22:33
    状态                         : 已连接
    SSID                         : 家庭网络
    BSSID                        : 00:11:22:33:44:55
    网络类型                      : Infrastructure
    无线电类型                    : 802.11ac
    身份验证                      : WPA2-Personal
    加密                         : AES-CCMP
    连接模式                      : 自动连接
    通道                         : 44
    接收速率 (Mbps)                : 866
    传输速率 (Mbps)                : 866
    信号                         : 99%
`

func TestParseNetshSSID(t *testing.T) {
	cases := []struct {
		name   string
		output string
		want   string
	}{
		{name: "english connected", output: englishNetsh, want: "HomeNet"},
		{name: "chinese connected", output: chineseNetsh, want: "家庭网络"},
		{
			name: "bssid line is ignored",
			output: `    State                          : connected
    BSSID                          : aa:bb:cc:dd:ee:ff
    SSID                           : CafeWiFi
`,
			want: "CafeWiFi",
		},
		{
			name: "not connected has no ssid",
			output: `    State                          : disconnected
    BSSID                          : aa:bb:cc:dd:ee:ff
`,
			want: "",
		},
		{
			name: "chinese disconnected has no ssid",
			output: `    状态                         : 已断开连接
    BSSID                        : aa:bb:cc:dd:ee:ff
    SSID                         : 旧网络
`,
			want: "",
		},
		{name: "empty output", output: "", want: ""},
		{name: "no colon lines", output: "garbage without separators\n", want: ""},
		{
			name: "state missing falls back to ssid",
			output: `    SSID                           : FallbackNet
`,
			want: "FallbackNet",
		},
		{
			name: "ssid with empty value is skipped",
			output: `    State                          : connected
    SSID                           :
`,
			want: "",
		},
		{
			name: "multiple interfaces picks the connected one",
			output: `Interface name : Wi-Fi 2
    State                          : disconnected
    SSID                           : OfficeNet

Interface name : Wi-Fi
    State                          : connected
    SSID                           : HomeNet
`,
			want: "HomeNet",
		},
		{
			name: "crlf line endings",
			output: "    State                          : connected\r\n    SSID                           : CRLFNet\r\n    BSSID                          : 11:22:33:44:55:66\r\n",
			want: "CRLFNet",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ParseNetshSSID(tc.output); got != tc.want {
				t.Errorf("ParseNetshSSID() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestParseNetshSSIDNeverReturnsBSSID(t *testing.T) {
	out := `    State                          : connected
    BSSID                          : de:ad:be:ef:00:11
`
	got := ParseNetshSSID(out)
	if got != "" {
		t.Fatalf("expected empty SSID, got %q", got)
	}
}
