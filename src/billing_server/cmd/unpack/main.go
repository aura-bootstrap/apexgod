// unpack 冒烟辅助:用 param_key 解 ParamPack 打印明文,供脚本核对下发内容。
// 用法:echo '<param_pack JSON>' | go run ./cmd/unpack <param_key_b64> <card_key> <nonce> <param_version>
package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"strconv"

	"fengshen-slicer/billingserver/internal/core"
)

func main() {
	if len(os.Args) != 5 {
		log.Fatal("用法: unpack <param_key_b64> <card_key> <nonce> <param_version>(pack JSON 从 stdin)")
	}
	key, err := base64.StdEncoding.DecodeString(os.Args[1])
	if err != nil {
		log.Fatalf("param_key base64: %v", err)
	}
	ver, err := strconv.ParseInt(os.Args[4], 10, 64)
	if err != nil {
		log.Fatalf("param_version: %v", err)
	}
	raw, _ := io.ReadAll(os.Stdin)
	var pack core.ParamPack
	if err := json.Unmarshal(raw, &pack); err != nil {
		log.Fatalf("param_pack JSON: %v", err)
	}
	var out map[string]any
	if err := core.UnpackParams(key, &pack, core.ParamAAD(os.Args[2], os.Args[3], ver), &out); err != nil {
		log.Fatalf("解包: %v", err)
	}
	b, _ := json.Marshal(out)
	fmt.Println(string(b))
}
