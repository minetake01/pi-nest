package voice

import (
	"regexp"

	"github.com/minetake01/pod-harness/backend/internal/program"
)

// platforms name the build for each system. The Vulkan ones use the GPU of any
// maker, and the CPU where there is none.
var platforms = map[string]string{
	"windows/amd64": "win-vulkan-x64.zip",
	"windows/arm64": "win-vulkan-arm64.zip",
	"linux/amd64":   "ubuntu-vulkan-x64.tar.gz",
	"linux/arm64":   "ubuntu-vulkan-arm64.tar.gz",
	"darwin/arm64":  "macos-arm64.tar.gz",
}

// testedBuild is installed when the stable release no longer says which build it
// is.
const testedBuild = "b13368"

var buildLink = regexp.MustCompile(`/releases/tag/(b\d+)`)

var llama = program.Definition{
	Name: "llama.cpp", Repository: "ggml-org/llama.cpp", Binary: "llama-server",
	Asset: func(build, goos, goarch string) string {
		suffix, ok := platforms[goos+"/"+goarch]
		if !ok {
			return ""
		}
		return "llama-" + build + "-bin-" + suffix
	},
	// The stable release has no files itself, and builds that are not stable
	// appear several times a day.
	Newest: func(notes string) string {
		if link := buildLink.FindStringSubmatch(notes); link != nil {
			return link[1]
		}
		return testedBuild
	},
}
