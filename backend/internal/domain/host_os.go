package domain

// These are the names every part of Pod Harness uses for a node's system.
const (
	Windows = "windows"
	MacOS   = "macos"
	Linux   = "linux"
)

var HostOSes = []string{Windows, MacOS, Linux}

// HostOS names the system that Go calls goos.
func HostOS(goos string) string {
	switch goos {
	case "windows":
		return Windows
	case "darwin":
		return MacOS
	default:
		return Linux
	}
}
