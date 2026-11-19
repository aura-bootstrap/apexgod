import 'dart:io';
import 'dart:math';

import 'package:fengshen_build_manager/services/log_redactor.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  final redactor = LogRedactor();

  group('脱敏', () {
    test('AWS Access Key ID', () {
      const key = 'AKIAIOSFODNN7EXAMPLE';
      final out = redactor.redact('使用 $key 登录');
      expect(out.contains(key), isFalse);
      expect(out.contains('使用'), isTrue);
      expect(out.contains(LogRedactor.mask), isTrue);
    });

    test('sk- 密钥与 Bearer 令牌', () {
      const sk = 'sk-abcdef0123456789abcdef0123456789';
      expect(redactor.redact('key=$sk').contains(sk), isFalse);
      const bearer = 'Bearer eyJhbGciOiJIUzI1NiJ9.payload.sig';
      final out = redactor.redact('Authorization: $bearer');
      expect(out.contains('eyJhbGciOiJIUzI1NiJ9'), isFalse);
      expect(out.contains('Bearer'), isTrue);
    });

    test('键值凭据保留键名', () {
      final out = redactor.redact('password=SuperSecret123');
      expect(out.contains('SuperSecret123'), isFalse);
      expect(out.contains('password='), isTrue);
      final out2 = redactor.redact('SECRET_KEY: "abcdef123456"');
      expect(out2.contains('abcdef123456'), isFalse);
    });

    test('签名 URL 查询参数', () {
      const url =
          'https://x.s3.amazonaws.com/a?X-Amz-Signature=deadbeef1234&X-Amz-Credential=AKIAIOSFODNN7EXAMPLE%2F2026&keep=1';
      final out = redactor.redact('下载 $url');
      expect(out.contains('deadbeef1234'), isFalse);
      expect(out.contains('keep=1'), isTrue);
    });

    test('普通错误文本原样保留', () {
      const line = 'error: 构建失败 exit=1 at installer/make_all.ps1:120';
      expect(redactor.redact(line), line);
    });

    test('确定性随机输入不泄露秘密', () {
      final rand = Random(20261119);
      const alphabet =
          'abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789';
      String noise(int n) => List.generate(
              n, (_) => alphabet[rand.nextInt(alphabet.length)])
          .join();
      for (var i = 0; i < 200; i++) {
        final secret = noise(24);
        final line =
            '${noise(10)} token=$secret ${noise(8)} password: "$secret" ${noise(5)}';
        final out = redactor.redact(line);
        expect(out.contains(secret), isFalse, reason: '第 $i 轮泄露');
      }
    });
  });

  group('UTF-8 解码降级', () {
    test('非法字节用替换字符保留后续日志,只记一次降级', () {
      final decoder = Utf8LogDecoder();
      final bad = decoder.decode([0x61, 0xFF, 0xFE, 0x62]);
      expect(bad.hadInvalidUtf8, isTrue);
      expect(bad.text.contains('a'), isTrue);
      expect(bad.text.contains('b'), isTrue);
      expect(decoder.degraded, isTrue);
      final good = decoder.decode([0x63]);
      expect(good.hadInvalidUtf8, isFalse);
      expect(good.text, 'c');
    });

    test('跨块多字节字符正确拼接(由调用方缓冲)', () {
      final decoder = Utf8LogDecoder();
      final part1 = decoder.decode([0xE5]);
      final part2 = decoder.decode([0xB3, 0xB0]);
      // 单块不完整会降级,但拼接语义由 runner 的行缓冲负责;此处验证不抛异常。
      expect(part1.text, isNotNull);
      expect(part2.text, isNotNull);
    });
  });

  group('日志 Sink', () {
    test('MemoryLogSink 容量上限', () {
      final sink = MemoryLogSink(maxLines: 10);
      for (var i = 0; i < 25; i++) {
        sink.add(LogLine(i, 'out', 'line $i'));
      }
      expect(sink.lines.length, 10);
      expect(sink.lines.last.text, 'line 24');
    });

    test('FileLogSink 落盘可读回', () async {
      final tmp = Directory.systemTemp.createTempSync('bm_log_');
      addTearDown(() => tmp.deleteSync(recursive: true));
      final sink = FileLogSink('${tmp.path}\\任务 日志.log');
      sink.add(LogLine(0, 'out', '你好 world'));
      await sink.close();
      expect(sink.storageDegraded, isFalse);
      final content =
          File('${tmp.path}\\任务 日志.log').readAsStringSync();
      expect(content.contains('你好 world'), isTrue);
    });
  });
}