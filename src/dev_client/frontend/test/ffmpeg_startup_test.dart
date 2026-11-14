import 'dart:async';

import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_dev_client/modes/traditional/app_state.dart';
import 'package:fengshen_dev_client/modes/traditional/engine_client.dart';
import 'package:fengshen_dev_client/modes/traditional/models.dart';

class _StartupClient extends EngineClient {
  final _events = StreamController<EngineEvent>();
  final List<String> order = [];
  int ffmpegCalls = 0;

  _StartupClient() {
    _events.onListen = () => order.add('events');
  }

  @override
  Stream<EngineEvent> events() => _events.stream;

  @override
  Future<Map<String, dynamic>> getConfig() async {
    order.add('config');
    return {
      'master': <String, dynamic>{},
      'clip': <String, dynamic>{},
      'dedup': <String, dynamic>{},
      'overlay': <String, dynamic>{},
      'encoding': <String, dynamic>{},
      'spec': <String, dynamic>{},
      'concurrency': <String, dynamic>{},
    };
  }

  @override
  Future<List<ConfigHistEntry>> configHistory() async => const [];

  @override
  Future<Map<String, dynamic>> ffmpegStatus() async {
    order.add('ffmpeg');
    ffmpegCalls++;
    if (ffmpegCalls < 4) {
      return {'phase': 'checking', 'ready': false, 'pct': 0};
    }
    return {
      'phase': 'ready',
      'ready': true,
      'pct': 1,
      'source': '内置',
      'encode_mode': 'gpu',
      'encode_codec': 'h264_nvenc',
      'cpu_usage': 0,
      'gpu_usage': 0,
      'process_count': 0,
    };
  }

  @override
  Future<Map<String, dynamic>> runState() async => {};

  @override
  Future<TaskWindow> tasks(
          {int beforeId = 0, int afterId = 0, int limit = 100}) async =>
      const TaskWindow([], 0, false, false);

  Future<void> close() => _events.close();
}

void main() {
  test('启动先订阅 SSE,短轮询持续对账直到 ffmpeg ready', () async {
    final client = _StartupClient();
    final state = AppState(client);

    await state.init();

    expect(client.order.indexOf('events'), lessThan(client.order.indexOf('ffmpeg')));
    expect(state.ffmpegPhase, 'checking');
    expect(client.ffmpegCalls, 1);

    await Future<void>.delayed(const Duration(milliseconds: 1700));

    expect(client.ffmpegCalls, greaterThanOrEqualTo(4));
    expect(state.ffmpegReady, isTrue);
    expect(state.ffmpegPhase, 'ready');
    expect(state.ffmpegInfo, 'ffmpeg 就绪(内置)');
    expect(state.encodeMode, 'gpu');

    await Future<void>.delayed(const Duration(milliseconds: 600));
    expect(client.ffmpegCalls, greaterThanOrEqualTo(4));

    state.dispose();
    await client.close();
  });
}
