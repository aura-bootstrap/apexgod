package main

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"time"

	"fengshen-slicer/model_center/integration"
)

//go:embed web/index.html web/styles.css web/app.js
var assets embed.FS

var buildVersion = "dev-local"

func main() {
	listen := flag.String("listen", "127.0.0.1:18120", "仅限本机回环监听地址")
	root := flag.String("root", "", "项目或受控安装根目录")
	rootKind := flag.String("root-kind", "development", "development 或 installed")
	data := flag.String("data", "", "独立路径登记目录")
	integrationData := flag.String("integration-data", "", "独立可信发现目录；空则不启用三端集成")
	info := flag.Bool("component-info", false, "仅输出组件元数据，不扫描或加载模型")
	flag.Parse()
	if *info {
		writeComponentInfo(os.Stdout)
		return
	}
	if err := run(*listen, *root, *rootKind, *data, *integrationData); err != nil {
		log.Fatal(err)
	}
}

func run(listen, root, rootKind, data, integrationData string) error {
	if err := validateListen(listen); err != nil {
		return err
	}
	resolved, layout, err := resolveStartupRoot(root, rootKind)
	if err != nil {
		return err
	}
	if data == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return err
		}
		data = filepath.Join(base, "FengshenSlicer", "model-center")
	}
	roots := []string{filepath.Join(resolved, "sidecar", "seed-vc", "checkpoints"), filepath.Join(resolved, "models")}
	if rootKind == "installed" {
		roots = nil
		for _, rel := range layout.ModelRoots {
			roots = append(roots, filepath.Join(resolved, filepath.FromSlash(rel)))
		}
	} else if home, err := os.UserHomeDir(); err == nil {
		roots = append(roots, filepath.Join(home, ".cache", "torch", "hub", "checkpoints"))
	}
	manager, err := newManagerAt(resolved, data, roots, rootKind)
	if err != nil {
		return err
	}
	defer manager.Close()
	manager.haarFiles = append([]string(nil), layout.HaarFiles...)
	listener, err := net.Listen("tcp", listen)
	if err != nil {
		return err
	}
	defer listener.Close()
	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		return err
	}
	address := listener.Addr().String()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	var host *integration.Host
	if integrationData != "" {
		host, err = integration.NewHost(integration.HostConfig{
			Config:  integration.Config{InstallRoot: resolved, Root: resolved, RootKind: rootKind, DataDir: integrationData},
			Address: address, Build: buildVersion,
			Health: func() integration.Health {
				state := "ready"
				switch manager.State().StorageError {
				case "":
				case "registration_unavailable", "registration_changed":
					state = "degraded"
				default:
					state = "read_only"
				}
				return integration.Health{UIAssetsReady: true, State: state}
			},
			Dependencies: manager.dependencySnapshot,
			Dashboard:    manager.dashboardSnapshot,
			Report:       manager.reportSnapshot,
			ModelFiles:   manager.modelFilesPage,
		})
		if err != nil {
			return err
		}
		if err = host.Register(); err != nil {
			return err
		}
		defer host.Close()
	}
	server := &http.Server{Handler: newHandler(manager, hex.EncodeToString(tokenBytes), address, host), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second}
	ipcDone := make(chan struct{})
	if host != nil {
		go func() {
			defer close(ipcDone)
			if err := host.ServeIPC(ctx); err != nil && ctx.Err() == nil {
				log.Print("可信集成通道已停止")
			}
		}()
	} else {
		close(ipcDone)
	}
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		manager.Close()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()
	log.Printf("本地模型管理中心 http://%s · 根目录 %s", address, resolved)
	err = server.Serve(listener)
	stop()
	if host != nil {
		_ = host.Close()
	}
	<-ipcDone
	<-shutdownDone
	if err == http.ErrServerClosed {
		return nil
	}
	return err
}

func validateListen(address string) error {
	host, port, err := net.SplitHostPort(address)
	if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		return fmt.Errorf("管理中心仅允许监听字面量回环 IP 地址")
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 0 || n > 65535 {
		return fmt.Errorf("监听端口无效")
	}
	return nil
}

func resolveRoot(path string) (string, error) {
	if path != "" {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return "", err
		}
		if !validProject(absolute) {
			return "", fmt.Errorf("项目根目录无效，缺少 sidecar 或 src/generation_server 目录")
		}
		return absolute, nil
	}
	path, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if validProject(path) {
			return path, nil
		}
		parent := filepath.Dir(path)
		if parent == path {
			return "", fmt.Errorf("请从项目目录启动，或使用 -root 指定项目根目录")
		}
		path = parent
	}
}
