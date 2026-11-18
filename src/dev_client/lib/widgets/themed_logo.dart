import 'package:flutter/material.dart';

import '../theme.dart';

class ThemedLogo extends StatelessWidget {
  final double size;
  final ImageErrorWidgetBuilder? errorBuilder;

  const ThemedLogo({super.key, required this.size, this.errorBuilder});

  @override
  Widget build(BuildContext context) {
    return ColorFiltered(
      colorFilter: ColorFilter.mode(context.tokens.primary, BlendMode.hue),
      child: Image.asset(
        'assets/logo.png',
        width: size,
        height: size,
        errorBuilder: errorBuilder,
      ),
    );
  }
}
