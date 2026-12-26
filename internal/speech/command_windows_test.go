package speech

import (
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestBackgroundCommand(t *testing.T) {
	if os.Getenv("DKST_TEST_CONSOLE_CHILD") == "1" {
		getConsoleWindow := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow")
		if hwnd, _, _ := getConsoleWindow.Call(); hwnd != 0 {
			t.Fatal("child process has a console")
		}
		if _, err := io.Copy(os.Stdout, os.Stdin); err != nil {
			t.Fatal(err)
		}
		fmt.Fprint(os.Stderr, "diagnostic")
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := backgroundCommand(t.Context(), exe, "-test.run=^TestBackgroundCommand$")
	cmd.Env = append(os.Environ(), "DKST_TEST_CONSOLE_CHILD=1")
	cmd.Stdin = strings.NewReader("음성 입력")
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "음성 입력") || !strings.Contains(string(out), "diagnostic") {
		t.Fatalf("background process: %v, output: %s", err, out)
	}
}
