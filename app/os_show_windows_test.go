// SPDX-License-Identifier: Unlicense OR MIT

package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	gowindows "golang.org/x/sys/windows"

	"github.com/yongjohnlee80/gio/app/internal/windows"
)

const (
	showChildMode = "GIO_TEST_SHOW_MODE" // the mode the child's window asks for
	showChildFile = "GIO_TEST_SHOW_FILE" // where the child writes how its window came up
)

// TestShowChild is no test of its own: it is the program that TestFirstShow starts.
func TestShowChild(t *testing.T) {
	file := os.Getenv(showChildFile)
	if file == "" {
		t.Skip("run by TestFirstShow")
	}
	var w Window
	switch os.Getenv(showChildMode) {
	case "maximized":
		w.Option(Maximized.Option())
	case "minimized":
		w.Option(Minimized.Option())
	}
	for {
		switch e := w.Event().(type) {
		case DestroyEvent:
			t.Fatalf("the window ended: %v", e.Err)
		case Win32ViewEvent:
			if !e.Valid() {
				continue
			}
			state := "normal"
			switch style := windows.GetWindowLong(gowindows.Handle(e.HWND), windows.GWL_STYLE); {
			case windows.IsIconic(gowindows.Handle(e.HWND)):
				state = "minimized"
			case style&windows.WS_MAXIMIZE != 0:
				state = "maximized"
			}
			if err := os.WriteFile(file, []byte(state), 0o600); err != nil {
				t.Fatal(err)
			}
			os.Exit(0)
		}
	}
}

// TestFirstShow: a program that was started minimized, as by a shortcut that hides a console, shows its
// window as the program asks. Started maximized, or asking for a minimized window itself, it gets that.
func TestFirstShow(t *testing.T) {
	const showMinNoActive = 7 // what a shortcut's "minimized" is
	for _, c := range []struct {
		start uint16
		mode  string
		want  string
	}{
		{showMinNoActive, "", "normal"},
		{windows.SW_SHOWMINIMIZED, "", "normal"},
		{showMinNoActive, "maximized", "maximized"},
		{showMinNoActive, "minimized", "minimized"},
		{windows.SW_SHOWNORMAL, "", "normal"},
		{windows.SW_SHOWMAXIMIZED, "", "maximized"},
		{windows.SW_SHOWNORMAL, "maximized", "maximized"},
	} {
		t.Run(fmt.Sprintf("started %d, asks %q", c.start, c.mode), func(t *testing.T) {
			if got := startShown(t, c.start, c.mode); got != c.want {
				t.Errorf("the window came up %s, want %s", got, c.want)
			}
		})
	}
}

// startShown starts TestShowChild with the show state start, and answers how its window came up.
func startShown(t *testing.T, start uint16, mode string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "state")
	t.Setenv(showChildFile, file)
	t.Setenv(showChildMode, mode)
	line, err := gowindows.UTF16PtrFromString(gowindows.ComposeCommandLine([]string{exe, "-test.run=^TestShowChild$"}))
	if err != nil {
		t.Fatal(err)
	}
	si := gowindows.StartupInfo{Flags: gowindows.STARTF_USESHOWWINDOW, ShowWindow: start}
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi gowindows.ProcessInformation
	if err := gowindows.CreateProcess(nil, line, nil, nil, false, gowindows.CREATE_NO_WINDOW, nil, nil, &si, &pi); err != nil {
		t.Fatal(err)
	}
	defer gowindows.CloseHandle(pi.Process)
	defer gowindows.CloseHandle(pi.Thread)
	if ev, err := gowindows.WaitForSingleObject(pi.Process, uint32((30 * time.Second).Milliseconds())); err != nil || ev != gowindows.WAIT_OBJECT_0 {
		_ = gowindows.TerminateProcess(pi.Process, 1)
		t.Fatalf("the program did not end: %v %v", ev, err)
	}
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("the program showed no window: %v", err)
	}
	return strings.TrimSpace(string(b))
}
