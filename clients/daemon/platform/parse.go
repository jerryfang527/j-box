package platform

import "strings"

// ParseNetshSSID extracts the SSID of the currently connected Wi-Fi
// interface from the output of "netsh wlan show interfaces".
//
// The function is deliberately a pure string parser so it can be unit
// tested on any platform. It understands both the English and the Chinese
// (简体中文) rendering of netsh output.
//
// Rules:
//   - only lines whose label is exactly "SSID" contribute a value; the
//     "BSSID" line (the access-point MAC) is always ignored;
//   - an interface only contributes when its state says it is connected
//     ("connected" / "已连接"); a disconnected interface yields no SSID;
//   - the first connected interface wins.
func ParseNetshSSID(output string) string {
	var (
		currentState string
		sawState     bool
		fallback     string
	)

	for _, raw := range strings.Split(output, "\n") {
		line := strings.TrimRight(raw, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		idx := strings.Index(line, ":")
		if idx < 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(line[:idx]))
		value := strings.TrimSpace(line[idx+1:])

		switch key {
		case "state", "状态":
			currentState = value
			sawState = true
		case "ssid":
			if value == "" {
				continue
			}
			if isConnectedState(currentState) {
				return value
			}
			if !sawState && fallback == "" {
				fallback = value
			}
		default:
			// "bssid" and every other label are ignored on purpose.
		}
	}
	return fallback
}

// isConnectedState reports whether a netsh "state" value means the
// interface is currently associated with an access point.
func isConnectedState(state string) bool {
	s := strings.ToLower(strings.TrimSpace(state))
	switch s {
	case "connected", "已连接":
		return true
	case "disconnected", "未连接", "已断开连接":
		return false
	}
	// Chinese netsh may append extra wording; "已连接" must still match
	// while "已断开连接" (which contains "连接" but not "已连接") must not.
	if strings.Contains(s, "已断开") {
		return false
	}
	return strings.Contains(s, "已连接")
}
