#!/usr/bin/env bash
# 版本号单一来源同步:VERSION → installer/setup.iss / src/user_client/frontend/pubspec.yaml / src/user_client/frontend/lib/app_shell.dart
# 用法: tools/sync_version.sh [新版本号]   (不带参数则以 VERSION 文件为准刷三处)
set -euo pipefail
cd "$(dirname "$0")/.."

if [ $# -ge 1 ]; then
  echo "$1" > VERSION
fi
ver=$(tr -d '[:space:]' < VERSION)
if ! [[ "$ver" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "VERSION 格式须为 x.y.z: $ver" >&2
  exit 1
fi

# installer/setup.iss: #define MyAppVersion "x.y.z"
sed -i -E "s/^#define MyAppVersion \"[^\"]+\"/#define MyAppVersion \"$ver\"/" installer/setup.iss

# src/user_client/frontend/pubspec.yaml: version: x.y.z+N(构建号保留已有的,+0 则补 1)
build=$(sed -n -E 's/^version: [0-9.]+[+]([0-9]+).*/\1/p' src/user_client/frontend/pubspec.yaml)
build=${build:-1}
sed -i -E "s/^version: .*/version: $ver+$build/" src/user_client/frontend/pubspec.yaml

# src/user_client/frontend/lib/app_shell.dart: const kAppVersion = 'x.y.z';
sed -i -E "s/^const kAppVersion = '[^']+';/const kAppVersion = '$ver';/" src/user_client/frontend/lib/app_shell.dart

echo "已同步版本 $ver(pubspec 构建号 $build):setup.iss / pubspec.yaml / kAppVersion"
