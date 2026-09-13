// cksmoke cardkey 客户端冒烟(tasks 8.7):对本地 dev 服务真跑一遍
// 生成授权码 → Guard.Activate → Check → FetchCore(verify-task+解包) → Zeroize。
//
//	用法: go run ./cmd/cksmoke -url http://127.0.0.1:18090 -token <会话令牌>
//	(会话令牌:先 POST /admin/login {username,password} 取得,须为 admin 角色)
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"fengshen-slicer/internal/cardkey"
	"fengshen-slicer/internal/config"
)

func main() {
	url := flag.String("url", "http://127.0.0.1:18090", "cardserver 地址")
	token := flag.String("token", "", "会话令牌(/admin/login 取得,须 admin 角色)")
	flag.Parse()
	if *token == "" {
		fmt.Fprintln(os.Stderr, "须传 -token")
		os.Exit(2)
	}
	ctx := context.Background()

	// 1) 管理端播种参数库(参考配方)
	coreJSON, _ := json.Marshal(config.DefaultCoreProfile())
	adminPutParams(*url, *token, coreJSON)
	fmt.Println("== 参数库已播种(DefaultCoreProfile)")

	// 2) 管理端生成一张卡
	card := adminGenerate(*url, *token)
	fmt.Println("== 生成授权码:", mask(card))

	// 3) 激活(param_key DPAPI 落盘到临时目录)
	dir, _ := os.MkdirTemp("", "cksmoke")
	defer os.RemoveAll(dir)
	g := &cardkey.Guard{
		ExeDir:        dir,
		Client:        &cardkey.Client{BaseURL: *url},
		MachineIDFunc: func() (string, bool, error) { return strings.Repeat("c5", 32), false, nil }, // 服务端机器码闸:64 位 hex
	}
	kf, err := g.Activate(ctx, card)
	check("Activate", err)
	fmt.Println("== 激活成功 expires_at:", kf.ExpiresAt)
	raw, _ := os.ReadFile(cardkey.KeyPath(dir))
	// v2 落盘:整体 DPAPI blob——无明文授权码/机器码/param_key 字段
	if !strings.Contains(string(raw), "\"blob\"") || strings.Contains(string(raw), "param_key_dpapi") || strings.Contains(string(raw), card) {
		fmt.Fprintln(os.Stderr, "!! cardkey.json v2 形态异常(应整体 DPAPI,无明文字段)")
		os.Exit(1)
	}
	fmt.Println("== cardkey.json v2 落盘(整体 DPAPI,无 param_key/授权码明文)")

	// 4) Check(verify 轻量闸门)
	check("Check", g.Check(ctx))
	fmt.Println("== Check(verify)通过")

	// 5) FetchCore:verify-task + 解包,band 两档
	cp, ver, err := g.FetchCore(ctx, json.RawMessage(`{"band":true,"target":100}`))
	check("FetchCore band=true", err)
	if cp.Master.Assembly.TargetDurationSec == 0 || cp.Overlay.TopBand.Opacity.Max == 0 {
		fmt.Fprintln(os.Stderr, "!! band=true 色带参数应非零")
		os.Exit(1)
	}
	fmt.Printf("== FetchCore band=true 解包成功(param_version=%d, target_length=%v)\n", ver, cp.Master.Assembly.TargetDurationSec)
	cardkey.Zeroize(cp)
	if !cp.IsZero() {
		fmt.Fprintln(os.Stderr, "!! Zeroize 后应全零")
		os.Exit(1)
	}
	fmt.Println("== Zeroize 后 CoreProfile 全零")

	cp2, _, err := g.FetchCore(ctx, json.RawMessage(`{"band":false,"target":100}`))
	check("FetchCore band=false", err)
	if cp2.Overlay.TopBand.Opacity.Min != 0 || cp2.Overlay.TopBand.Opacity.Max != 0 || cp2.Overlay.TopBand.HeightPX.Max != 0 ||
		cp2.Overlay.BottomBand.Opacity.Min != 0 || cp2.Overlay.BottomBand.Opacity.Max != 0 || cp2.Overlay.BottomBand.HeightPX.Max != 0 {
		fmt.Fprintln(os.Stderr, "!! band=false 色带参数应置零")
		os.Exit(1)
	}
	fmt.Println("== FetchCore band=false 色带已置零(服务端策略生效)")
	cardkey.Zeroize(cp2)

	fmt.Println()
	fmt.Println("== cardkey 冒烟全部通过 ==")
}

func adminPutParams(url, token string, payload []byte) {
	body, _ := json.Marshal(map[string]any{"payload": json.RawMessage(payload)})
	req, _ := http.NewRequest("PUT", url+"/admin/params", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	check("PUT /admin/params", err)
	defer resp.Body.Close()
	var r map[string]any
	data, _ := io.ReadAll(resp.Body)
	json.Unmarshal(data, &r)
	if r["ok"] != true {
		fmt.Fprintln(os.Stderr, "!! PUT params:", string(data))
		os.Exit(1)
	}
}

func adminGenerate(url, token string) string {
	req, _ := http.NewRequest("POST", url+"/admin/cards/generate",
		strings.NewReader(`{"count":1,"batch":"cksmoke","valid_days":1}`))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	check("generate", err)
	defer resp.Body.Close()
	var r map[string]any
	data, _ := io.ReadAll(resp.Body)
	json.Unmarshal(data, &r)
	if r["ok"] != true {
		fmt.Fprintln(os.Stderr, "!! generate:", string(data))
		os.Exit(1)
	}
	msg, _ := r["message"].(string)
	return strings.TrimSpace(strings.Split(msg, "\n")[0])
}

func mask(k string) string {
	if len(k) <= 9 {
		return k
	}
	return k[:5] + "…" + k[len(k)-4:]
}

func check(step string, err error) {
	if err != nil {
		fmt.Fprintf(os.Stderr, "!! %s 失败: %v(提示: %s)\n", step, err, cardkey.Hint(err))
		os.Exit(1)
	}
}
