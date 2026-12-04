// The parity check's yt-dlp: testlib's fake, as a program (no network).
package main

import (
	"os"

	"tubegrab/internal/testlib"
)

func main() {
	os.Exit(testlib.FakeYtdlpMain(os.Args[1:]))
}
