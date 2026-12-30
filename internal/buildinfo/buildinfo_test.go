package buildinfo

import (
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
)

func TestInfoString(t *testing.T) {
	platform := "\nПлатформа: " + runtime.GOOS + "/" + runtime.GOARCH + ", " + runtime.Version()

	tests := []struct {
		name string
		info Info
		want string
	}{
		{
			name: "ничего не известно",
			want: "Версия: N/A\nДата сборки: N/A\nКоммит: N/A",
		},
		{
			name: "известно всё",
			info: Info{Version: "v1.0.0", Date: "2026-12-28T12:00:00Z", Commit: "1bbcb0c"},
			want: "Версия: v1.0.0\nДата сборки: 2026-12-28T12:00:00Z\nКоммит: 1bbcb0c",
		},
		{
			name: "нет только даты",
			info: Info{Version: "v1.0.0", Commit: "1bbcb0c"},
			want: "Версия: v1.0.0\nДата сборки: N/A\nКоммит: 1bbcb0c",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.info.String(); got != tt.want+platform {
				t.Errorf("String() = %q, want %q", got, tt.want+platform)
			}
		})
	}
}

func TestWithEmbedded(t *testing.T) {
	embedded := &debug.BuildInfo{
		Main:     debug.Module{Version: "v0.9.0"},
		Settings: []debug.BuildSetting{{Key: "GOOS", Value: "linux"}, {Key: "vcs.revision", Value: "abc123"}},
	}

	t.Run("пустые поля берутся из бинарника", func(t *testing.T) {
		got := Info{}.withEmbedded(embedded)
		if want := (Info{Version: "v0.9.0", Commit: "abc123"}); got != want {
			t.Errorf("withEmbedded() = %+v, want %+v", got, want)
		}
	})

	t.Run("значения линкера важнее", func(t *testing.T) {
		set := Info{Version: "v1.0.0", Date: "2026-12-28T12:00:00Z", Commit: "1bbcb0c"}
		if got := set.withEmbedded(embedded); got != set {
			t.Errorf("withEmbedded() = %+v, want %+v", got, set)
		}
	})
}

func TestNewKeepsLinkerValues(t *testing.T) {
	got := New("v1.2.3", "2026-12-28T12:00:00Z", "1bbcb0c").String()

	for _, want := range []string{"v1.2.3", "2026-12-28T12:00:00Z", "1bbcb0c"} {
		if !strings.Contains(got, want) {
			t.Errorf("New().String() = %q, want it to contain %q", got, want)
		}
	}
}
