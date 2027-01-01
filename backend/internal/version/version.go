// Package version names this build of Pod Harness.
package version

// Version is set by the release build.
var Version = "dev"

// Protocol numbers what the devices say to each other. A GUI and a node need a
// Hub with the same number.
const Protocol = 9

// About is what a device tells of the program it runs.
type About struct {
	Version  string `json:"version"`
	Protocol int    `json:"protocol_version"`
}

// Hello answers whoever wants to know that this device is there.
func Hello() About { return About{Version: Version, Protocol: Protocol} }

// Mismatch says what to update when the Hub speaks another protocol than this
// device, which own names. It is empty when they fit.
func Mismatch(hub int, own string) string {
	switch {
	case hub < Protocol:
		return "Hub のバージョンが古いため、接続できません。Hub を更新してください"
	case hub > Protocol:
		return own + "のバージョンが Hub より古いため、接続できません。" + own + "を更新してください"
	}
	return ""
}
