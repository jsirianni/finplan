package config

import (
	"strings"
	"testing"
)

func TestLoggingSettings(t *testing.T) {
	c, err := Load(flagsFor(t), home)
	defaults := Logging{Output: "stdio", MaxSizeMB: 100, MaxBackups: 7, MaxAgeDays: 30, Compress: true}
	if err != nil || c.Logging != defaults {
		t.Fatal(c.Logging, err)
	}
	path := fileFor(t, `logging:
  output: file
  file:
    path: local.log
    rotation:
      max_size_mb: 2
      max_age_days: 15
      max_backups: 1
      compress: true
`)
	t.Setenv("FINPLAN_LOGGING_FILE_ROTATION_MAX_SIZE_MB", "3")
	t.Setenv("FINPLAN_LOGGING_FILE_ROTATION_COMPRESS", "true")
	c, err = Load(flagsFor(t, "--config", path, "--logging-file-rotation-compress=false"), home)
	want := Logging{Output: "file", Path: "local.log", MaxSizeMB: 3, MaxBackups: 1, MaxAgeDays: 15, Compress: false}
	if err != nil || c.Logging != want {
		t.Fatal(c.Logging, err)
	}
	c, err = Load(flagsFor(t, "--config", path, "--logging-output=stdio"), home)
	if err != nil || c.Logging.Output != "stdio" || !c.Logging.Compress {
		t.Fatal(c.Logging, err)
	}
}
func TestInvalidLoggingSettings(t *testing.T) {
	for _, args := range [][]string{
		{"--logging-output=file"}, {"--logging-output=file", "--logging-file-path= "}, {"--logging-output=secret-value"},
		{"--logging-file-rotation-max-age-days=106752"}, {"--logging-file-rotation-max-size-mb=0"},
		{"--logging-file-rotation-max-backups=-1"}, {"--logging-file-rotation-max-backups=2147483648"},
		{"--logging-file-rotation-compress=secret-value"},
	} {
		if _, err := Load(flagsFor(t, args...), home); err == nil || strings.Contains(err.Error(), "secret-value") {
			t.Fatal(args, err)
		}
	}
}
