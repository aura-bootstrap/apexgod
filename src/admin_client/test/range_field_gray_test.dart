import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:fengshen_admin_client/api.dart';
import 'package:fengshen_admin_client/config_def.dart';
import 'package:fengshen_admin_client/pages/config_form_page.dart';
import 'package:fengshen_admin_client/state.dart';
import 'package:fengshen_admin_client/theme.dart';
import 'package:fengshen_admin_client/widgets/param_field.dart';

/// 去重页「色温温度」RangeField 灰块(ErrorWidget)回归 fuzz:
/// 值形态 / 焦点竞态 / 远端接管 / 回流 / 卸载 全组合下不得抛异常或装 ErrorWidget。
class _FakeApi extends AdminApi {
  _FakeApi() : super('', '');

  int version = 7;
  Completer<void>? gate; // 非空时 params 挂起,模拟加载在途
  Map<String, dynamic> payload = {
    'dedup': {
      'color_adjustment': {
        'temperature_kelvin': {'min': 3000, 'max': 8000},
        'temperature_mix_ratio': {'min': 0.3, 'max': 0.7},
      },
    },
  };

  @override
  Future<ParamsSnapshot> params() async {
    final g = gate;
    if (g != null) await g.future;
    return ParamsSnapshot(version, jsonEncode(payload));
  }

  @override
  Future<int> putParams(
    Map<String, dynamic> p, {
    required int baseVersion,
  }) async {
    if (baseVersion != version) {
      throw const ApiException(409, 'CONFLICT', '冲突');
    }
    payload = jsonDecode(jsonEncode(p)) as Map<String, dynamic>;
    return ++version;
  }
}

const _ctMin = Key('range-dedup.color_adjustment.temperature_kelvin-min');
const _ctMax = Key('range-dedup.color_adjustment.temperature_kelvin-max');
const _ctSlider = Key('range-dedup.color_adjustment.temperature_kelvin');

Widget _harness(AdminState st) => MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(
        body: ConfigFormPage(
          store: st.paramsV2,
          page: configPages.firstWhere((p) => p.navId == 'dedup'),
          disabledRule: fieldDisabled,
        ),
      ),
    );

AdminState _state(_FakeApi api) {
  final st = AdminState();
  st.apiFactory = (_, _) => api;
  return st;
}

void _checkClean(WidgetTester t) {
  expect(t.takeException(), isNull);
  expect(find.byType(ErrorWidget), findsNothing);
}

void _setRemote(_FakeApi api, AdminState st, Object? ct) {
  final payload = jsonDecode(jsonEncode(api.payload)) as Map<String, dynamic>;
  final colorAdjustment =
      (payload['dedup'] as Map)['color_adjustment'] as Map;
  if (ct == null) {
    colorAdjustment.remove('temperature_kelvin');
  } else {
    colorAdjustment['temperature_kelvin'] = ct;
  }
  api.payload = payload;
  st.paramsV2.applyRemote(jsonDecode(jsonEncode(api.payload)) as Map<String, dynamic>,
      version: ++api.version);
}

Future<void> _pumpPage(WidgetTester t, AdminState st) async {
  t.view.physicalSize = const Size(1280, 2400);
  t.view.devicePixelRatio = 1.0;
  addTearDown(t.view.resetPhysicalSize);
  await t.pumpWidget(_harness(st));
  await t.pumpAndSettle();
}

void main() {
  test('去重页帧率插值字段定义完整', () {
    final dedup = configPages.singleWhere((p) => p.navId == 'dedup');
    final fields = dedup.groups.expand((g) => g.fields).toList();
    expect(fields.length, 79);
    final temporal = dedup.groups.singleWhere((g) => g.title == '时域处理');
    expect(temporal.fields.map((f) => f.key), [
      'dedup.temporal_processing.frame_rate_candidates_fps',
      'dedup.temporal_processing.interpolation_probability',
      'dedup.temporal_processing.interpolation_mode',
      'dedup.temporal_processing.black_frame_ratio',
      'dedup.temporal_processing.drop_probability',
      'dedup.temporal_processing.drop_candidates_fps',
    ]);
    final mode = fields.singleWhere(
        (f) => f.key == 'dedup.temporal_processing.interpolation_mode');
    expect(mode.kind, FieldKind.dropdown);
    expect(mode.options, ['linear', 'blend', 'duplicate', 'black']);
    expect(mode.optionLabels, {
      'linear': '线性插值',
      'blend': '帧混合插值',
      'duplicate': '重复帧插值',
      'black': '黑屏帧插值',
    });
    final geometry = dedup.groups.singleWhere((g) => g.title == '几何变换');
    expect(geometry.fields.map((f) => f.key), containsAll([
      'dedup.geometry_transform.drift_amplitude_px',
      'dedup.geometry_transform.drift_speed_px_per_sec',
      'dedup.geometry_transform.drift_path',
      'dedup.geometry_transform.zoom_keyframe_ratio',
      'dedup.geometry_transform.zoom_ease',
    ]));
    final softGlow = dedup.groups.singleWhere((g) => g.title == '分层柔光');
    expect(softGlow.fields.map((f) => f.key), [
      'dedup.soft_glow.probability',
      'dedup.soft_glow.blend_mode',
      'dedup.soft_glow.opacity',
      'dedup.soft_glow.implementation',
      'dedup.soft_glow.sigma',
    ]);
    final encVar = dedup.groups.singleWhere((g) => g.title == '编码扰动');
    expect(encVar.fields.map((f) => f.key), [
      'dedup.encoding_variation.crf_candidates',
      'dedup.encoding_variation.gop_jitter',
    ]);
    final gop = encVar.fields.singleWhere(
        (f) => f.key == 'dedup.encoding_variation.gop_jitter');
    expect(gop.kind, FieldKind.range);
    expect(gop.rangeInteger, isTrue);
    final containerMeta = dedup.groups.singleWhere((g) => g.title == '容器元数据');
    expect(containerMeta.fields.map((f) => f.key), [
      'dedup.container_metadata.metadata_jitter',
    ]);
    expect(containerMeta.fields.single.kind, FieldKind.bool);
    final master = configPages.singleWhere((p) => p.navId == 'master');
    final transition = master.groups.singleWhere((g) => g.title == '段间转场');
    expect(transition.fields.map((f) => f.key), [
      'master.transition.probability',
      'master.transition.kind',
      'master.transition.frames',
    ]);
    final frames = transition.fields.singleWhere(
        (f) => f.key == 'master.transition.frames');
    expect(frames.kind, FieldKind.range);
    expect(frames.rangeInteger, isTrue);
  });

  testWidgets('值形态:null/num/list/半缺/字符串/反序/超程/负值 均不装 ErrorWidget', (t) async {
    final api = _FakeApi();
    final st = _state(api);
    await _pumpPage(t, st);
    _checkClean(t);
    final shapes = <Object?>[
      null,
      5000,
      [3000, 8000],
      {'min': 3000},
      {'min': '3000', 'max': '8000'},
      {'min': 8000, 'max': 3000},
      {'min': 40000, 'max': 40000},
      {'min': -100, 'max': -10},
      {'min': 0, 'max': 0},
    ];
    for (final s in shapes) {
      _setRemote(api, st, s);
      await t.pumpAndSettle();
      _checkClean(t);
    }
  });

  testWidgets('逐键入 max 再失焦 + 远端回显同值', (t) async {
    final api = _FakeApi();
    final st = _state(api);
    await _pumpPage(t, st);
    for (final s in ['4', '40', '400', '4000', '40000']) {
      await t.enterText(find.byKey(_ctMax), s);
      await t.pump();
      _checkClean(t);
    }
    await t.tap(find.text('去重'));
    await t.pumpAndSettle();
    _checkClean(t);
    _setRemote(api, st, {
      'min': 3000,
      'max': 40000,
    });
    await t.pumpAndSettle();
    _checkClean(t);
    await t.pump(const Duration(seconds: 2));
    await t.pumpAndSettle();
    _checkClean(t);
  });

  testWidgets('焦点在 max 时远端接管改值,随后失焦提交', (t) async {
    final api = _FakeApi();
    final st = _state(api);
    await _pumpPage(t, st);
    await t.tap(find.byKey(_ctMax));
    await t.pump();
    await t.enterText(find.byKey(_ctMax), '400');
    await t.pump();
    _setRemote(api, st, {
      'min': 2000,
      'max': 9000,
    });
    await t.pumpAndSettle();
    _checkClean(t);
    await t.tap(find.text('去重'));
    await t.pumpAndSettle();
    _checkClean(t);
    await t.pump(const Duration(seconds: 2));
    await t.pumpAndSettle();
    _checkClean(t);
  });

  testWidgets('失焦与远端接管同一同步块(焦点竞态)', (t) async {
    final api = _FakeApi();
    final st = _state(api);
    await _pumpPage(t, st);
    await t.tap(find.byKey(_ctMin));
    await t.pump();
    await t.enterText(find.byKey(_ctMin), '2500');
    await t.pump();
    // 同一步:点别处(触发失焦 commit)与远端接管(触发 didUpdateWidget)交织
    await t.tap(find.text('去重'));
    _setRemote(api, st, {
      'min': 4000,
      'max': 7000,
    });
    await t.pump();
    _checkClean(t);
    await t.pumpAndSettle();
    _checkClean(t);
    await t.pump(const Duration(seconds: 2));
    await t.pumpAndSettle();
    _checkClean(t);
  });

  testWidgets('拖滑杆中途远端接管', (t) async {
    final api = _FakeApi();
    final st = _state(api);
    await _pumpPage(t, st);
    final g = TesterGesture(t);
    await g.startDrag(find.byKey(_ctSlider));
    _setRemote(api, st, {
      'min': 1000,
      'max': 10000,
    });
    await t.pump();
    _checkClean(t);
    await g.endDrag();
    await t.pumpAndSettle();
    _checkClean(t);
    await t.pump(const Duration(seconds: 2));
    await t.pumpAndSettle();
    _checkClean(t);
  });

  testWidgets('焦点在框内时窗口宽窄回流(列数切换)', (t) async {
    final api = _FakeApi();
    final st = _state(api);
    await _pumpPage(t, st);
    await t.tap(find.byKey(_ctMax));
    await t.pump();
    t.view.physicalSize = const Size(700, 860);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    await t.pumpAndSettle();
    _checkClean(t);
    t.view.physicalSize = const Size(1280, 860);
    await t.pumpAndSettle();
    _checkClean(t);
  });

  testWidgets('焦点在框内时整页卸载', (t) async {
    final api = _FakeApi();
    final st = _state(api);
    await _pumpPage(t, st);
    await t.tap(find.byKey(_ctMax));
    await t.pump();
    await t.enterText(find.byKey(_ctMax), '5555');
    await t.pump();
    await t.pumpWidget(const SizedBox());
    await t.pump(const Duration(seconds: 2)); // store 活得比页久,防抖 Timer 需跑完
    await t.pumpAndSettle();
    _checkClean(t);
  });

  testWidgets('一帧内连续两次远端接管', (t) async {
    final api = _FakeApi();
    final st = _state(api);
    await _pumpPage(t, st);
    _setRemote(api, st, {
      'min': 2000,
      'max': 6000,
    });
    _setRemote(api, st, {
      'min': 5000,
      'max': 9000,
    });
    await t.pump();
    _checkClean(t);
    await t.pumpAndSettle();
    _checkClean(t);
  });

  testWidgets('加载未完成时操作控件,随后加载完成接管', (t) async {
    final api = _FakeApi()..gate = Completer<void>();
    final st = _state(api);
    t.view.physicalSize = const Size(1280, 2400);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    await t.pumpWidget(_harness(st));
    await t.pump(); // 加载在途:spinner 态
    api.gate!.complete();
    await t.pumpAndSettle();
    _checkClean(t);
    await t.tap(find.byKey(_ctMax));
    await t.pump();
    await t.enterText(find.byKey(_ctMax), '6000');
    await t.pump();
    _checkClean(t);
    await t.tap(find.text('去重'));
    await t.pumpAndSettle();
    _checkClean(t);
    await t.pump(const Duration(seconds: 2));
    await t.pumpAndSettle();
    _checkClean(t);
  });

  testWidgets('按住滑杆期间远端接管,再松手', (t) async {
    final api = _FakeApi();
    final st = _state(api);
    await _pumpPage(t, st);
    final g = TesterGesture(t);
    await g.startDrag(find.byKey(_ctSlider));
    await g.moveMore(const Offset(40, 0));
    _setRemote(api, st, {
      'min': 2000,
      'max': 9000,
    });
    await t.pump();
    _checkClean(t);
    await g.moveMore(const Offset(-20, 0));
    await g.endDrag();
    await t.pumpAndSettle();
    _checkClean(t);
    await t.pump(const Duration(seconds: 2));
    await t.pumpAndSettle();
    _checkClean(t);
  });
  testWidgets('数值 chips 回写整数数组', (t) async {
    for (final item in [
      (key: 'dedup.encoding_variation.crf_candidates', initial: [26], tap: '27', want: [26, 27]),
      (key: 'dedup.audio_adjustment.eq_bands', initial: [80], tap: '250', want: [80, 250]),
    ]) {
      Object? emitted;
      await t.pumpWidget(MaterialApp(theme: buildAppTheme(), home: Scaffold(
        body: buildFieldControl(
          def: FieldDef(item.key, item.key, FieldKind.chips,
              options: item.key.endsWith('crf_candidates')
                  ? ['26', '27', '28']
                  : ['80', '250', '800']),
          value: item.initial,
          onChanged: (key, value) {
            expect(key, item.key);
            emitted = value;
          },
        ),
      )));
      await t.tap(find.text(item.tap));
      await t.pump();
      expect(emitted, item.want);
      expect((emitted as List).every((value) => value is int), isTrue);
    }
    expect(t.takeException(), isNull);
  });
}

class TesterGesture {
  TesterGesture(this.t);
  final WidgetTester t;
  TestGesture? _g;

  Future<void> startDrag(Finder f) async {
    final rect = t.getRect(f);
    final thumb = Offset(
      rect.left + 24 + (rect.width - 48) * (2 / 9),
      rect.center.dy,
    );
    _g = await t.startGesture(thumb);
    await t.pump();
    await _g!.moveBy(const Offset(30, 0));
    await t.pump();
  }

  Future<void> moveMore(Offset d) async {
    await _g!.moveBy(d);
    await t.pump();
  }

  Future<void> endDrag() async {
    await _g!.up();
    _g = null;
  }
}
