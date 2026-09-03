// 桌面/移动:从进程环境变量 CARDKEY_URL 读服务地址。
// 未设置或为空返回 null,由调用方回落到线上默认地址。
import 'dart:io';

String? envServerUrl() {
  final v = Platform.environment['CARDKEY_URL']?.trim();
  return (v == null || v.isEmpty) ? null : v;
}
