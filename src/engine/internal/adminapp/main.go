package adminapp

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"fengshen-slicer/engine/assetclient"
	"fengshen-slicer/engine/internal/channel"
	"fengshen-slicer/engine/internal/shared/centerproc"
	"fengshen-slicer/engine/internal/shared/dataroot"
	"fengshen-slicer/engine/internal/shared/pidfile"
)

func Run() {
	serve := flag.Bool("serve", false, "run the localhost admin engine")
	port := flag.Int("port", 0, "loopback port (0 selects a free port)")
	standalone := flag.Bool("standalone", false, "do not exit when stdin closes (standalone scripts)")
	flag.Parse()
	if !*serve {
		fmt.Fprintln(os.Stderr, "specify -serve")
		os.Exit(2)
	}
	upstream, err := resolveUpstream(os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	srv, err := newServer(upstream, nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	exe, _ := os.Executable()
	exeDir, _ := filepath.Abs(filepath.Dir(exe))
	// 配置根=~/.fengshen/slicer/admin(FENGSHEN_DATA_DIR 可覆盖);remember 凭据落此。
	configRoot, cfgRootErr := dataroot.ConfigRoot(channel.Admin)
	if cfgRootErr != nil {
		fmt.Fprintln(os.Stderr, "配置根解析失败,回落安装目录:", cfgRootErr)
		configRoot = exeDir
	}
	dataroot.Migrate(channel.Admin, exeDir, "")
	srv.rememberStore = newFileRememberStore(configRoot, os.Getenv)
	// 按端独立中心:admin 启动期不拉起(可连外部实例),连接失败时
	// Manager 按 PID 检查机制按需重拉(见 ensureCenter)。
	assets, assetsErr := assetclient.LoadDefault(configRoot)
	if assetsErr != nil {
		fmt.Fprintln(os.Stderr, "assets manifest unavailable; manifest-based resources are disabled:", assetsErr)
	}
	centerMgr := centerproc.NewManager(string(channel.Admin), configRoot, assets.RuntimeBinDir)
	defer centerMgr.Close()
	srv.centerMgr = centerMgr
	// PID 落渠道配置根:脚本启动与 UI 直接拉起都登记,供停止脚本与重启检查读取。
	pidPath := filepath.Join(configRoot, "engine-admin.pid")
	if err := pidfile.Write(pidPath); err != nil {
		fmt.Fprintln(os.Stderr, "PID 文件写入失败:", err)
	}
	defer pidfile.Remove(pidPath)
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("PORT=%d\n", listener.Addr().(*net.TCPAddr).Port)
	fmt.Printf("TOKEN=%s\n", srv.localToken)
	stdinClosed := make(chan struct{})
	if !*standalone {
		go func() {
			_, _ = io.Copy(io.Discard, os.Stdin)
			close(stdinClosed)
		}()
	}
	httpServer := &http.Server{Handler: srv.routes(), ReadHeaderTimeout: 5 * time.Second}
	serveErrors := make(chan error, 1)
	go func() { serveErrors <- httpServer.Serve(listener) }()
	select {
	case <-stdinClosed:
		if err := httpServer.Close(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		<-serveErrors
	case err := <-serveErrors:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
}

func randomToken() (string, error) {
	var value [32]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(value[:]), nil
}
