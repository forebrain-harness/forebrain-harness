// installassets installs the runtime asset files beside a forebrain binary.
// Every build that produces a binary someone runs installs them this way —
// make build, the npm platform packages, the container image, the test
// drivers — so what is installed is exactly the list the runtime reads
// (llm.assetEntries).
//
// Usage, from the repository root:
//
//	go run ./cmd/installassets <directory holding the forebrain binary> [target goos]
//
// The target GOOS is this system's unless a cross-build names the one its
// binary runs on: the assets marked for a platform ride only with it.
package main

import (
	"fmt"
	"os"
	"runtime"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
)

func main() {
	if len(os.Args) < 2 || len(os.Args) > 3 {
		fmt.Fprintln(os.Stderr, "usage: installassets <bin-dir> [target goos]")
		os.Exit(2)
	}
	target := runtime.GOOS
	if len(os.Args) == 3 {
		target = os.Args[2]
	}
	if err := llm.InstallAssetsFor(target, "assets", os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, "installassets:", err)
		os.Exit(1)
	}
}
