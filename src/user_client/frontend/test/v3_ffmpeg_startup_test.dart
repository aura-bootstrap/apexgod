import 'dart:async';

import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/modes/ai/app_state.dart';
import 'package:fengshen_user_client/cardkey.dart';
import 'package:fengshen_user_client/modes/ai/engine_client.dart';
import 'package:fengshen_user_client/modes/ai/models.dart';

class _StartupClient extends EngineClient {
  final _events = StreamController<EngineEvent>();
  final List<String> order = [];
  int ffmpegCalls = 0;
  int configCalls = 0;
  final configRefreshes = <bool>[];
  Object? configError;
  int eventCancels = 0;
  int eventTransportCloses = 0;
  Future<void>? eventCancelBarrier;
  bool active = false;

  _StartupClient() {
    _events.onListen = () => order.add('events');
    _events.onCancel = () {
      eventCancels++;
      order.add('cancelEvents');
      return eventCancelBarrier;
    };
  }

  @override
  Stream<EngineEvent> events() => _events.stream;

  @override
  void closeEvents() {
    eventTransportCloses++;
    order.add('closeEvents');
  }

  @override
  Future<Map<String, dynamic>> getConfig({bool refresh = true}) async {
    order.add('config');
    configCalls++;
    configRefreshes.add(refresh);
    final error = configError;
    if (error != null) throw error;
    return {'ui': {'prompt_placeholder': '本地 V3 配置'}};
  }

  @override
  Future<CardkeyStatus> cardkeyStatus() async => active
      ? const CardkeyStatus(true, 'AAAA-****-****-DDDD',
          '0123-4567-89AB-CDEF', 0, 1893456000, 1, 'active')
      : CardkeyStatus.inactive;

  @override
  Future<CardkeyStatus> cardkeyReconcile() => cardkeyStatus();

  @override
  Future<CardkeyStatus> cardkeyActivate(String cardKey) async {
    active = true;
    return cardkeyStatus();
  }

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
      'opencl': true,
      'opencl_checked': true,
      'encode_mode': 'gpu',
      'encode_codec': 'h264_nvenc',
    };
  }

  @override
  Future<RunStateInfo> runState() async => const RunStateInfo();

  @override
  Future<TaskWindow> tasks(
          {int beforeSequence = 0,
          int afterSequence = 0,
          int limit = 100}) async =>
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
    expect(state.ffmpegInfo, 'FFmpeg 已连接(内置)');
    expect(state.openCLStatusLabel, 'OpenCL 可用');
    expect(state.encodeMode, 'gpu');

    await Future<void>.delayed(const Duration(milliseconds: 600));
    expect(client.ffmpegCalls, greaterThanOrEqualTo(4));

    state.dispose();
    await client.close();
  });

  test('激活启动先读缓存再后台刷新,刷新失败保留最后有效配置', () async {
    final client = _StartupClient()..active = true;
    final state = AppState(client);

    await state.init();

    expect(client.configRefreshes, [false, true]);
    final cached = state.config;
    client.configError = StateError('offline');
    await state.refreshConfig();
    expect(state.config, cached);

    state.dispose();
    await client.close();
  });

  test('全新未激活启动保留激活入口,激活后读取 V3 配置', () async {
    final client = _StartupClient();
    final state = AppState(client);

    await state.init();

    expect(state.cardkey.isInactive, isTrue);
    expect(state.engineConnected, isTrue);
    expect(client.configCalls, 0);

    await state.activateCard('AAAA-BBBB-CCCC-DDDD');

    expect(state.cardkey.isActive, isTrue);
    expect(client.configCalls, 1);
    expect(state.config['ui'], {'prompt_placeholder': '本地 V3 配置'});

    state.dispose();
    await client.close();
  });

  test('关闭先断开事件连接并等待一次 SSE 取消,销毁后忽略晚期事件', () async {
    final client = _StartupClient();
    final state = AppState(client);
    await state.init();

    await state.shutdown();
    await state.shutdown();
    state.dispose();
    state.handleEvent(const EngineEvent(type: 'log', msg: 'late'));

    expect(client.eventTransportCloses, 1);
    expect(client.eventCancels, 1);
    expect(client.order.indexOf('closeEvents'),
        lessThan(client.order.indexOf('cancelEvents')));
    expect(state.logs, isEmpty);
    await client.close();
  });

  test('空闲 SSE 取消永不完成时关闭有界返回', () async {
    final client = _StartupClient();
    final barrier = Completer<void>();
    client.eventCancelBarrier = barrier.future;
    final state = AppState(client);
    await state.init();

    await state.shutdown().timeout(const Duration(seconds: 2));

    expect(client.eventTransportCloses, 1);
    expect(client.eventCancels, 1);
    state.dispose();
    barrier.complete();
    await client.close();
  });

  test('事件传输断开导致取消报错时关闭仍正常完成', () async {
    final client = _StartupClient();
    final state = AppState(client);
    await state.init();
    final barrier = Completer<void>();
    client.eventCancelBarrier = barrier.future;

    final stopping = state.shutdown();
    barrier.completeError(StateError('connection closed'));
    await stopping;

    expect(client.eventTransportCloses, 1);
    expect(client.eventCancels, 1);
    state.dispose();
    await client.close();
  });
}
