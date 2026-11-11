module fengshen-slicer/engine

go 1.25.0

replace fengshen-slicer/generation_server => ../generation_server

replace fengshen-slicer/engine => ../../engine

replace fengshen-slicer/assetclient => ../assetclient

require fengshen-slicer/generation_server v0.0.0

replace fengshen-slicer/billingserver => ../billing_server
