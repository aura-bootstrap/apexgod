// 桌面/移动:从进程环境变量 CARDKEY_URL 读服务地址(仅调试/内部构建)。
// 发布版(Release)一律忽略环境变量——防环境变量劫持把管理会话令牌
// 打到攻击者服务器(审计发现);未设置或为空返回 null,由调用方回落线上默认。
import 'dart:io';

import 'package:flutter/foundation.dart';

String? envServerUrl() {
  if (kReleaseMode) return null;
  final v = Platform.environment['CARDKEY_URL']?.trim();
  return (v == null || v.isEmpty) ? null : v;
}
