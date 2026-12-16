package main

import "testing"

func TestParseFFmpegVersionOutput(t *testing.T) {
	out := "ffmpeg version N-129241-g05c674c913-20261123 Copyright (c) 2000-2026 the FFmpeg developers\n" +
		"built with gcc 16.2.0 (crosstool-NG 1.29.0.36_fbb6372)\n" +
		"configuration: --prefix=/ffbuild/prefix --enable-gpl\n" +
		"libavutil      61. 21.100 / 61. 21.100\n" +
		"libavcodec     63. 28.100 / 63. 28.100\n" +
		"libavformat    63. 21.100 / 63. 21.100\n"
	version, number, build, config, libs := parseFFmpegVersionOutput(out)
	if version != "ffmpeg version N-129241-g05c674c913-20261123 Copyright (c) 2000-2026 the FFmpeg developers" {
		t.Fatalf("version = %q", version)
	}
	if number != "N-129241-g05c674c913-20261123" {
		t.Fatalf("versionNumber = %q", number)
	}
	if build != "gcc 16.2.0 (crosstool-NG 1.29.0.36_fbb6372)" {
		t.Fatalf("build = %q", build)
	}
	if config != "--prefix=/ffbuild/prefix --enable-gpl" {
		t.Fatalf("configuration = %q", config)
	}
	if len(libs) != 3 || libs[0] != "libavutil      61. 21.100 / 61. 21.100" {
		t.Fatalf("libraries = %#v", libs)
	}
}

func TestClassifyFFmpegVersion(t *testing.T) {
	kind, commit, extra := classifyFFmpegVersion("N-129241-g05c674c913-20261123", "--prefix=/x --extra-version=20261123")
	if kind != "nightly" || commit != "05c674c913" || extra != "20261123" {
		t.Fatalf("nightly classification = %q %q %q", kind, commit, extra)
	}
	kind, commit, extra = classifyFFmpegVersion("7.1", "--prefix=/x")
	if kind != "release" || commit != "" || extra != "" {
		t.Fatalf("release classification = %q %q %q", kind, commit, extra)
	}
}
