import 'dart:convert';
import 'dart:io';

/// 日志脱敏:覆盖常见令牌、密钥、签名 URL 查询参数与凭据赋值。
/// 只替换敏感值本身,保留键名与上下文。
class LogRedactor {
  static final List<RegExp> _valuePatterns = [
    // AWS Access Key ID
    RegExp(r'\bAKIA[0-9A-Z]{16}\b'),
    // sk- 前缀密钥
    RegExp(r'\bsk-[A-Za-z0-9_\-]{16,}\b'),
    // Bearer 令牌
    RegExp(r'(Bearer\s+)[A-Za-z0-9_\-\.=+/]{8,}', caseSensitive: false),
    // 键值赋值:password/secret/token/apikey 等(Bearer 值除外,交由上一条处理)
    RegExp(
      r'((?:password|passwd|pwd|secret|secret_key|secretkey|token|api[_-]?key|access[_-]?key|accesskey|authorization|card[_-]?key|development[_-]?key)\s*[:=]\s*)(["\x27]?)(?!Bearer\b)[^\s"\x27,;&]{4,}',
      caseSensitive: false,
    ),
    // 签名 URL 查询参数
    RegExp(
      r'((?:X-Amz-Signature|X-Amz-Credential|X-Amz-Security-Token|X-Amz-Algorithm|Signature|AWSAccessKeyId|security-token|session[_-]?token)=)[^&\s"]+',
      caseSensitive: false,
    ),
  ];

  static const String mask = '[REDACTED]';

  String redact(String line) {
    var out = line;
    out = out.replaceAllMapped(_valuePatterns[0], (_) => mask);
    out = out.replaceAllMapped(_valuePatterns[1], (_) => mask);
    // Bearer 必须先于键值规则,避免 authorization: Bearer <token> 的令牌残留。
    out = out.replaceAllMapped(
        _valuePatterns[2], (m) => '${m[1]}$mask');
    out = out.replaceAllMapped(
        _valuePatterns[3], (m) => '${m[1]}${m[2]}$mask${m[2]}');
    out = out.replaceAllMapped(
        _valuePatterns[4], (m) => '${m[1]}$mask');
    return out;
  }
}

class DecodedLogLine {
  final String text;
  final bool hadInvalidUtf8;

  const DecodedLogLine(this.text, {this.hadInvalidUtf8 = false});
}

/// UTF-8 解码,非法字节用替换字符保留后续日志,并记录一次降级。
class Utf8LogDecoder {
  bool _degraded = false;
  bool get degraded => _degraded;

  DecodedLogLine decode(List<int> bytes) {
    final text = const Utf8Decoder(allowMalformed: true).convert(bytes);
    final invalid = text.contains('�');
    if (invalid) _degraded = true;
    return DecodedLogLine(text, hadInvalidUtf8: invalid);
  }
}

class LogLine {
  final int seq;
  final String stream; // 'out' | 'err' | 'sys'
  final String text;
  final DateTime at;

  LogLine(this.seq, this.stream, this.text, {DateTime? at})
      : at = at ?? DateTime.now();

  String get display => '[#$seq][$stream] $text';
}

abstract interface class LogSink {
  void add(LogLine line);
  Future<void> close();
  String? get filePath;
  bool get storageDegraded;
}

class MemoryLogSink implements LogSink {
  final List<LogLine> lines = [];
  final int maxLines;

  MemoryLogSink({this.maxLines = 20000});

  @override
  void add(LogLine line) {
    lines.add(line);
    if (lines.length > maxLines) {
      lines.removeRange(0, lines.length - maxLines);
    }
  }

  @override
  Future<void> close() async {}

  @override
  String? get filePath => null;

  @override
  bool get storageDegraded => false;
}

/// 文件日志 Sink;落盘失败时保留内存日志并标记存储降级。
class FileLogSink implements LogSink {
  final MemoryLogSink _memory = MemoryLogSink();
  final String path;
  IOSink? _sink;
  bool _degraded = false;
  bool _closed = false;

  FileLogSink(this.path) {
    try {
      final file = File(path);
      file.parent.createSync(recursive: true);
      _sink = file.openWrite(mode: FileMode.write, encoding: utf8);
    } catch (_) {
      _degraded = true;
    }
  }

  @override
  void add(LogLine line) {
    _memory.add(line);
    final sink = _sink;
    if (sink == null || _closed) return;
    try {
      sink.writeln(line.display);
    } catch (_) {
      _degraded = true;
    }
  }

  List<LogLine> get memoryLines => _memory.lines;

  @override
  Future<void> close() async {
    _closed = true;
    final sink = _sink;
    if (sink != null) {
      try {
        await sink.flush();
        await sink.close();
      } catch (_) {
        _degraded = true;
      }
    }
  }

  @override
  String? get filePath => _degraded && _sink == null ? null : path;

  @override
  bool get storageDegraded => _degraded;
}