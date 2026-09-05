// dumpdefaults 打印 dev_client 全量默认参数(config.Default())为 JSON。
// dev_client 不连服务器,全部参数本地处理;本工具用于把其参数集导出成 JSON 以便对比。
// 用法:go run ./cmd/dumpdefaults > dev_client_params.json
package main

import (
	"encoding/json"
	"fmt"
	"os"

	"fengshen-slicer/internal/config"
)

func main() {
	out, err := json.MarshalIndent(config.Default(), "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(string(out))
}
