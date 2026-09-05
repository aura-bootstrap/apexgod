// keytool 冒烟辅助(与客户端同式,本地冒烟脚本用;不参与部署):
//
//	keytool proof  <paramKeyB64> <project> <cardKey> <machineHash> <ts> <nonce>
//	    输出同机幂等重激活的持有证明(hex HMAC-SHA256)
//	keytool unwrap <oldKeyB64> <wrappedB64> <cardKey> <nonce>
//	    用旧 param_key 解封服务端封装回传的新 param_key,输出 base64
package main

import (
	"encoding/base64"
	"fmt"
	"os"
	"strconv"

	"fengshen-slicer/cardserver/internal/core"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	switch os.Args[1] {
	case "proof":
		if len(os.Args) != 8 {
			usage()
		}
		pk := mustB64(os.Args[2])
		ts, err := strconv.ParseInt(os.Args[6], 10, 64)
		if err != nil {
			fmt.Fprintln(os.Stderr, "ts 非法:", err)
			os.Exit(2)
		}
		fmt.Println(core.ReactivateProof(pk, os.Args[3], os.Args[4], os.Args[5], ts, os.Args[7]))
	case "unwrap":
		if len(os.Args) != 6 {
			usage()
		}
		old := mustB64(os.Args[2])
		pt, err := core.UnpackParamKey(old, os.Args[3], core.WrapAAD(os.Args[4], os.Args[5]))
		if err != nil {
			fmt.Fprintln(os.Stderr, "解封失败:", err)
			os.Exit(1)
		}
		fmt.Println(base64.StdEncoding.EncodeToString(pt))
	default:
		usage()
	}
}

func mustB64(s string) []byte {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(b) != 32 {
		fmt.Fprintln(os.Stderr, "key 须为 base64(32 字节)")
		os.Exit(2)
	}
	return b
}

func usage() {
	fmt.Fprintln(os.Stderr, "用法: keytool proof <paramKeyB64> <project> <cardKey> <machineHash> <ts> <nonce>")
	fmt.Fprintln(os.Stderr, "      keytool unwrap <oldKeyB64> <wrappedB64> <cardKey> <nonce>")
	os.Exit(2)
}
