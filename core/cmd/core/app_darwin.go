//go:build desktop

package main

/*
#cgo LDFLAGS: -framework AppKit
#include <stdlib.h>
void showLaunchError(const char *message);
void runDesktopUI(char *address, int owner);
*/
import "C"

import (
	"context"
	"embed"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

//go:embed dist
var resources embed.FS

func init() {
	// AppKit must run on the process's initial thread.
	runtime.LockOSThread()
}

func main() {
	port := flag.Int("port", 8787, "loopback HTTP port")
	manual := flag.Bool("no-browser", false, "print the URL and run in the terminal without opening a browser")
	flag.Parse()

	addr := fmt.Sprintf("127.0.0.1:%d", *port)
	var closeCore func()
	var err error
	if *port < 1 || *port > 65535 {
		err = fmt.Errorf("端口范围为 1–65535，请使用有效端口重新打开应用。")
	} else {
		closeCore, err = startApp(addr)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		if !*manual {
			message := C.CString(err.Error())
			C.showLaunchError(message)
			C.free(unsafe.Pointer(message))
		}
		os.Exit(1)
	}
	var owner C.int
	if closeCore != nil {
		owner = 1
		defer closeCore()
	}
	url := "http://" + addr + "/"
	if *manual {
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		fmt.Println(url)
		if closeCore != nil {
			<-ctx.Done()
		}
		return
	}
	address := C.CString(url)
	defer C.free(unsafe.Pointer(address))
	C.runDesktopUI(address, owner)
}

func startApp(addr string) (func(), error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return nil, fmt.Errorf("无法定位用户数据目录。请使用当前用户重新打开应用。")
	}
	assets, err := fs.Sub(resources, "dist")
	if err != nil {
		return nil, fmt.Errorf("无法读取应用资源。请重新安装 AI 面试机。")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	type result struct {
		stop func()
		err  error
	}
	ready := make(chan result)
	go func() {
		stop, err := launchDesktop(ctx, addr, filepath.Join(dir, "ainterview"), assets)
		select {
		case ready <- result{stop, err}:
		case <-ctx.Done():
			if stop != nil {
				stop()
			}
		}
	}()
	select {
	case res := <-ready:
		if res.err != nil && ctx.Err() != nil {
			return nil, desktopTimeout(addr)
		}
		return res.stop, res.err
	case <-ctx.Done():
		return nil, desktopTimeout(addr)
	}
}

//export openPractice
func openPractice(address *C.char) *C.char {
	err := openBrowser(context.Background(), C.GoString(address), func(ctx context.Context, url string) error {
		return exec.CommandContext(ctx, "/usr/bin/open", url).Run()
	})
	if err != nil {
		return C.CString(err.Error())
	}
	return nil
}
