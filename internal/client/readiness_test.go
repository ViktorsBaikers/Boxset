package client

import "testing"

func TestNativeReadiness(t *testing.T) {
	media := []ManifestEntry{{Path: "Release.2024.mkv", SizeBytes: 100}}
	cases := []struct {
		name string
		in   ReadinessInput
		want Readiness
		code string
	}{
		{"completed complete manifest ready", ReadinessInput{State: ItemCompleted, ContentPath: "/media/Done", ManifestComplete: true, Entries: media}, ReadinessReady, ""},
		{"postprocessing not ready", ReadinessInput{State: ItemDownloading, Reason: "postprocessing"}, ReadinessNotReady, "postprocessing"},
		{"downloading not ready", ReadinessInput{State: ItemDownloading}, ReadinessNotReady, "downloading"},
		{"failed rejected", ReadinessInput{State: ItemFailed, Reason: "client_failed"}, ReadinessRejected, "client_failed"},
		{"removed rejected", ReadinessInput{State: ItemRemoved}, ReadinessRejected, "client_removed"},
		{"unknown state unknown", ReadinessInput{State: ""}, ReadinessUnknown, "state_unknown"},
		{"completed without storage unknown", ReadinessInput{State: ItemCompleted, ManifestComplete: true, Entries: media}, ReadinessUnknown, "missing_storage"},
		{"incomplete manifest unknown", ReadinessInput{State: ItemCompleted, ContentPath: "/media/Done", ManifestComplete: false, Entries: media}, ReadinessUnknown, "manifest_incomplete"},
		{"empty manifest unknown", ReadinessInput{State: ItemCompleted, ContentPath: "/media/Done", ManifestComplete: true}, ReadinessUnknown, "manifest_incomplete"},
		{"changed root unknown", ReadinessInput{State: ItemCompleted, ContentPath: "/media/Done", RootRevision: 2, ExpectedRootRevision: 1, ManifestComplete: true, Entries: media}, ReadinessUnknown, "root_changed"},
		{"symlink rejected", ReadinessInput{State: ItemCompleted, ContentPath: "/media/Done", ManifestComplete: true, Entries: []ManifestEntry{{Path: "Release.mkv", Symlink: true}}}, ReadinessRejected, "unsafe_symlink"},
		{"absolute entry rejected", ReadinessInput{State: ItemCompleted, ContentPath: "/media/Done", ManifestComplete: true, Entries: []ManifestEntry{{Path: "/etc/passwd.mkv"}}}, ReadinessRejected, "unsafe_manifest"},
		{"dotdot entry rejected", ReadinessInput{State: ItemCompleted, ContentPath: "/media/Done", ManifestComplete: true, Entries: []ManifestEntry{{Path: "../escape.mkv"}}}, ReadinessRejected, "unsafe_manifest"},
		{"partial alongside media not ready", ReadinessInput{State: ItemCompleted, ContentPath: "/media/Done", ManifestComplete: true, Entries: []ManifestEntry{{Path: "Release.mkv", SizeBytes: 1}, {Path: "Release.mkv.part", SizeBytes: 1}}}, ReadinessNotReady, "incomplete_output"},
		{"temp alongside media not ready", ReadinessInput{State: ItemCompleted, ContentPath: "/media/Done", ManifestComplete: true, Entries: []ManifestEntry{{Path: "Release.mkv", SizeBytes: 1}, {Path: "junk.tmp", SizeBytes: 1}}}, ReadinessNotReady, "incomplete_output"},
		{"multivolume not ready", ReadinessInput{State: ItemCompleted, ContentPath: "/media/Done", ManifestComplete: true, Entries: []ManifestEntry{{Path: "Release.mkv", SizeBytes: 1}, {Path: "Release.par2", SizeBytes: 1}}}, ReadinessNotReady, "incomplete_output"},
		{"numbered volume not ready", ReadinessInput{State: ItemCompleted, ContentPath: "/media/Done", ManifestComplete: true, Entries: []ManifestEntry{{Path: "Release.mkv", SizeBytes: 1}, {Path: "disc.001", SizeBytes: 1}}}, ReadinessNotReady, "incomplete_output"},
		{"no media rejected", ReadinessInput{State: ItemCompleted, ContentPath: "/media/Done", ManifestComplete: true, Entries: []ManifestEntry{{Path: "SUCCESS", SizeBytes: 1}, {Path: "notes.nfo", SizeBytes: 1}}}, ReadinessRejected, "not_media"},
		{"negative size rejected", ReadinessInput{State: ItemCompleted, ContentPath: "/media/Done", ManifestComplete: true, Entries: []ManifestEntry{{Path: "Release.mkv", SizeBytes: -1}}}, ReadinessRejected, "unsafe_manifest"},
		{"sidecar ignored ready", ReadinessInput{State: ItemCompleted, ContentPath: "/media/Done", ManifestComplete: true, Entries: []ManifestEntry{{Path: "Release.mkv", SizeBytes: 1}, {Path: "Release.nfo", SizeBytes: 1}, {Path: "sub", Dir: true}}}, ReadinessReady, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := AssessReadiness(tc.in)
			if got.Readiness != tc.want || got.Code != tc.code {
				t.Fatalf("readiness = %s/%s, want %s/%s", got.Readiness, got.Code, tc.want, tc.code)
			}
			if tc.want == ReadinessReady && len(got.Members) != 1 {
				t.Fatalf("ready members = %v, want exactly the media member", got.Members)
			}
			if tc.want != ReadinessReady && len(got.Members) != 0 {
				t.Fatalf("non-ready members = %v, want none admitted", got.Members)
			}
		})
	}
}
