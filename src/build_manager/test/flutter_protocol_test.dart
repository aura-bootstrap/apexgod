import 'dart:async';
import 'dart:convert';

import 'package:fengshen_build_manager/services/flutter_run_protocol.dart';
import 'package:flutter_test/flutter_test.dart';

class _SinkCollector implements StreamSink<List<int>> {
  final List<int> bytes = [];

  @override
  void add(List<int> data) => bytes.addAll(data);

  @override
  void addError(Object error, [StackTrace? stackTrace]) {}

  @override
  Future<void> addStream(Stream<List<int>> stream) async {
    await for (final data in stream) {
      add(data);
    }
  }

  @override
  Future<void> close() async {}

  @override
  Future<void> get done => Future<void>.value();

  String get text => String.fromCharCodes(bytes);

  List<Map<String, dynamic>> get messages => text
      .split('\n')
      .where((l) => l.trim().isNotEmpty)
      .expand((l) {
        // daemon 线协议:请求必须是数组包裹,与 flutter tool 实际解析一致。
        final decoded = jsonDecode(l);
        if (decoded is List) {
          return decoded.whereType<Map<String, dynamic>>();
        }
        throw FormatException('请求必须是 JSON 数组: $l');
      })
      .toList();
}

void main() {
  group('FlutterRunProtocol', () {
    test('app.start → app.started 序列跟踪 appId 与就绪', () async {
      final protocol = FlutterRunProtocol();
      expect(protocol.ready, isFalse);
      expect(protocol.appId, isNull);
      protocol.feed('[{"event":"app.start","params":{"appId":"app-1"}}]');
      expect(await protocol.appIdReady, 'app-1');
      expect(protocol.appId, 'app-1');
      expect(protocol.ready, isFalse);
      protocol.feed('[{"event":"app.started","params":{"appId":"app-1"}}]');
      expect(protocol.ready, isTrue);
      protocol.close();
    });

    test('单对象事件(无数组包裹)也可解析', () async {
      final protocol = FlutterRunProtocol();
      protocol.feed('{"event":"app.start","params":{"appId":"app-2"}}');
      expect(await protocol.appIdReady, 'app-2');
      protocol.feed('{"event":"app.started","params":{"appId":"app-2"}}');
      expect(protocol.ready, isTrue);
      protocol.close();
    });

    test('乱序响应按请求 ID 配对', () async {
      final protocol = FlutterRunProtocol();
      final sink = _SinkCollector();
      protocol.feed('[{"event":"app.start","params":{"appId":"app-1"}}]');
      final first = protocol.requestRestart(sink);
      final second = protocol.requestRestart(sink, fullRestart: true);
      expect(first, isNot(second));
      final firstFuture = protocol.responseOf(first);
      final secondFuture = protocol.responseOf(second);
      protocol.feed('[{"id":$second,"result":{"code":0}}]');
      protocol.feed('[{"id":$first,"result":true}]');
      expect((await secondFuture)['id'], second);
      expect((await firstFuture)['id'], first);
      protocol.close();
    });

    test('错误响应以异常完成', () async {
      final protocol = FlutterRunProtocol();
      final sink = _SinkCollector();
      final id = protocol.requestRestart(sink);
      final future = protocol.responseOf(id);
      protocol.feed('[{"id":$id,"error":"reload rejected"}]');
      await expectLater(future, throwsA(predicate((e) => '$e'.contains('reload rejected'))));
      protocol.close();
    });

    test('result false 或非零 code 视为失败', () async {
      final protocol = FlutterRunProtocol();
      final sink = _SinkCollector();
      final a = protocol.requestRestart(sink);
      final aFuture = protocol.responseOf(a);
      protocol.feed('[{"id":$a,"result":false}]');
      await expectLater(aFuture, throwsA(anything));
      final b = protocol.requestRestart(sink);
      final bFuture = protocol.responseOf(b);
      protocol.feed('[{"id":$b,"result":{"code":1}}]');
      await expectLater(bFuture, throwsA(anything));
      protocol.close();
    });

    test('非法 JSON 与 daemon 杂音被容忍', () {
      final protocol = FlutterRunProtocol();
      protocol.feed('');
      protocol.feed('   ');
      protocol.feed('Launching lib\\main.dart on Windows...');
      protocol.feed('[broken json');
      protocol.feed('{"event":"daemon.connected","params":{"version":"1.0"}}');
      protocol.feed('[{"event":"app.debugPort","params":{"port":12345}}]');
      protocol.feed('42');
      protocol.feed('"just a string"');
      expect(protocol.ready, isFalse);
      expect(protocol.appId, isNull);
      protocol.close();
    });

    test('app.log 转发到 logs 流与 onLog 回调', () async {
      final protocol = FlutterRunProtocol();
      final received = <String>[];
      final callback = <String>[];
      protocol.onLog = callback.add;
      final sub = protocol.logs.listen(received.add);
      protocol.feed('[{"event":"app.log","params":{"appId":"app-1","log":"第一行"}}]');
      protocol.feed('{"event":"app.log","params":{"log":"第二行"}}');
      await Future<void>.delayed(Duration.zero);
      expect(received, ['第一行', '第二行']);
      expect(callback, ['第一行', '第二行']);
      await sub.cancel();
      protocol.close();
    });

    test('requestRestart 写入 fullRestart=false 的协议 JSON', () async {
      final protocol = FlutterRunProtocol();
      final sink = _SinkCollector();
      protocol.feed('[{"event":"app.start","params":{"appId":"app-9"}}]');
      final id = protocol.requestRestart(sink);
      expect(sink.text.endsWith('\n'), isTrue);
      final message = sink.messages.single;
      expect(message['id'], id);
      expect(message['method'], 'app.restart');
      expect(message['params'], {'appId': 'app-9', 'fullRestart': false});
      protocol.feed('[{"id":$id,"result":true}]');
      await protocol.responseOf(id);
      protocol.close();
    });

    test('requestRestart fullRestart=true 与后续请求 ID 递增', () async {
      final protocol = FlutterRunProtocol();
      final sink = _SinkCollector();
      protocol.feed('[{"event":"app.start","params":{"appId":"app-9"}}]');
      final a = protocol.requestRestart(sink, fullRestart: true);
      final b = protocol.requestRestart(sink);
      expect(b, greaterThan(a));
      expect(sink.messages.first['params']['fullRestart'], isTrue);
      expect(sink.messages.last['params']['fullRestart'], isFalse);
      protocol.close();
    });

    test('sendStop 写入 app.stop 与 appId', () {
      final protocol = FlutterRunProtocol();
      final sink = _SinkCollector();
      protocol.feed('[{"event":"app.start","params":{"appId":"app-3"}}]');
      protocol.sendStop(sink);
      final message = sink.messages.single;
      expect(message['method'], 'app.stop');
      expect(message['params'], {'appId': 'app-3'});
      expect(message['id'], isA<int>());
      expect(sink.text.endsWith('\n'), isTrue);
      protocol.close();
    });

    test('close 使未完成请求立即失败而非空等', () async {
      final protocol = FlutterRunProtocol();
      final sink = _SinkCollector();
      final id = protocol.requestRestart(sink);
      final future = protocol.responseOf(id);
      protocol.close();
      await expectLater(future, throwsA(predicate((e) => '$e'.contains('已退出'))));
    });

    test('未知请求 ID 的 responseOf 报错', () async {
      final protocol = FlutterRunProtocol();
      await expectLater(protocol.responseOf(99), throwsA(isA<StateError>()));
      protocol.close();
    });
  });
}