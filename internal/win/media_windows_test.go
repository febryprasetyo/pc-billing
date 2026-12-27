//go:build windows

package win

import "testing"

func TestFindYouTubeWindowsSharesOneCallback(t *testing.T) {
	for i := 1; i <= 2500; i++ {
		findYouTubeWindows()
	}
}
