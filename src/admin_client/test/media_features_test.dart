import 'dart:convert';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:fengshen_admin_client/api.dart';
import 'package:fengshen_admin_client/config_def.dart';
import 'package:fengshen_admin_client/pages/config_form_page.dart';
import 'package:fengshen_admin_client/state.dart';
import 'package:fengshen_admin_client/theme.dart';

class _API extends AdminApi {
  _API():super('','');
  Map<String,dynamic> data={'dedup':{'display_matrix':{'zero_key_values':false}}};
  int version=1;
  @override
  Future<ParamsSnapshot> params({required ConfigTrack track}) async => ParamsSnapshot(version,jsonEncode(data));
  @override
  Future<int> putParams(Map<String,dynamic> p,{required ConfigTrack track,required int baseVersion}) async {
    expect(baseVersion,version);
    data=jsonDecode(jsonEncode(p)) as Map<String,dynamic>;
    return ++version;
  }
}
void main(){
  testWidgets('matrix switch saves true and false to versioned server params',(t)async{
    final api=_API();
    final state=AdminState()..apiFactory=(_,_)=>api;
    addTearDown(state.dispose);
    final group=configPages.singleWhere((p)=>p.navId=='dedup').groups.singleWhere((g)=>g.title=='显示矩阵');
    await t.pumpWidget(MaterialApp(theme:buildAppTheme(),home:Scaffold(body:
      ConfigFormPage(store:state.paramsV2,page:ConfigPage('dedup','去重','',[group]),disabledRule:fieldDisabled))));
    await t.pumpAndSettle();
    expect(find.text('矩阵关键值设置为0',findRichText:true),findsOneWidget);
    for(final enabled in [true,false]){
      await t.tap(find.byType(Switch));
      await t.pump(const Duration(seconds:2));
      await t.pumpAndSettle();
      expect(getPath(api.data,'dedup.display_matrix.zero_key_values'),enabled);
    }
    expect(t.takeException(),isNull);
  });
  test('fusion defaults and full mode definitions match new behavior',(){
    final fields=configPages.expand((p)=>p.groups).expand((g)=>g.fields).toList();
    expect(fields.map((f)=>f.key),contains('clip.cropping.max_head_trim_sec'));
    expect(fields.where((f)=>f.key.startsWith('overlay.template_fusion.')).length,4);
    expect(fieldDisabled({'clip':{'cropping':{'mode':'full'}}},'clip.cropping.micro_segment_count'),true);
  });
  test('bookends entries exist and paths gate on their switches',(){
    final fields=configPages.expand((p)=>p.groups).expand((g)=>g.fields).toList();
    expect(fields.where((f)=>f.key.startsWith('clip.bookends.')).length,4);
    expect(fieldDisabled({'clip':{'bookends':{'intro_enabled':false}}},'clip.bookends.intro_path'),true);
    expect(fieldDisabled({'clip':{'bookends':{'intro_enabled':true}}},'clip.bookends.intro_path'),false);
    expect(fieldDisabled({'clip':{'bookends':{'outro_enabled':false}}},'clip.bookends.outro_path'),true);
    expect(fieldDisabled({'clip':{'bookends':{'outro_enabled':true}}},'clip.bookends.outro_path'),false);
  });
}
