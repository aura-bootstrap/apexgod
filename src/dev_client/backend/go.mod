module fengshen-slicer

go 1.25.0

replace fengshen-slicer/centerclient => ../../centerclient

replace fengshen-slicer/assetclient => ../../assetclient

require (
	fengshen-slicer/assetclient v0.0.0
	fengshen-slicer/centerclient v0.0.0
	fengshen-slicer/generation_server v0.0.0
	golang.org/x/image v0.45.0
	golang.org/x/sys v0.47.0
	modernc.org/sqlite v1.57.0
)

replace fengshen-slicer/generation_server => ../../generation_server

require (
	github.com/dustin/go-humanize v1.0.1 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/ncruces/go-strftime v1.0.0 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	golang.org/x/text v0.41.0 // indirect
	modernc.org/libc v1.74.4 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.11.0 // indirect
)
