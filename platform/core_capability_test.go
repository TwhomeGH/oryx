package main

import "testing"

func TestCoreCapabilitiesVerdict(t *testing.T) {
	cases := []struct {
		name string
		caps []coreCapability
		want string
	}{
		{
			name: "all supported is compatible",
			caps: []coreCapability{
				{ID: "rtmp", Required: true, Supported: true},
				{ID: "hls", Required: false, Supported: true},
			},
			want: "compatible",
		},
		{
			name: "missing optional is partial",
			caps: []coreCapability{
				{ID: "rtmp", Required: true, Supported: true},
				{ID: "webrtc", Required: false, Supported: false},
			},
			want: "partial",
		},
		{
			name: "missing required is incompatible",
			caps: []coreCapability{
				{ID: "rtmp", Required: true, Supported: true},
				{ID: "hooks", Required: true, Supported: false},
				{ID: "webrtc", Required: false, Supported: false},
			},
			want: "incompatible",
		},
		{
			name: "no capabilities is incompatible rather than vacuously compatible",
			caps: nil,
			want: "incompatible",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := coreCapabilitiesVerdict(tc.caps); got != tc.want {
				t.Fatalf("verdict = %q, want %q", got, tc.want)
			}
		})
	}
}
