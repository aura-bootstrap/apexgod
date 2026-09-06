import 'package:flutter_test/flutter_test.dart';
import 'package:fengshen_user_client/responsive.dart';

void main() {
  test('内容区限宽:≥1500 限 1100,否则铺满', () {
    expect(Responsive.contentMaxWidth(2560), 1100);
    expect(Responsive.contentMaxWidth(1500), 1100);
    expect(Responsive.contentMaxWidth(1280), 1280);
    expect(Responsive.contentMaxWidth(1100), 1100);
  });

  test('字段网格:≥900 双列,否则单列', () {
    expect(Responsive.fieldColumns(1020), 2);
    expect(Responsive.fieldColumns(899), 1);
  });

  test('任务卡网格:3/2/1 列', () {
    expect(Responsive.taskColumns(1200), 3);
    expect(Responsive.taskColumns(800), 2);
    expect(Responsive.taskColumns(600), 1);
  });
}
