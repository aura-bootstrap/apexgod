import 'package:flutter/widgets.dart';

Future<void> initAdminWindow({required String title}) async {}

class AdminWindowFrame extends StatelessWidget {
  final Widget child;
  final String versionLabel;

  const AdminWindowFrame({
    super.key,
    required this.child,
    required this.versionLabel,
  });

  @override
  Widget build(BuildContext context) => child;
}
