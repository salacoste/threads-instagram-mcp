package media

import (
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-06-03-6
// FR-052 AC3
func TestS3Config_EndpointProfiles(t *testing.T) {
	testkit.NoNetwork(t)

	cases := []struct {
		name          string
		cfg           S3Config
		wantRegion    string
		wantPathStyle string
	}{
		{
			name:          "aws",
			cfg:           S3Config{Endpoint: "s3.eu-west-1.amazonaws.com", Bucket: "b"},
			wantRegion:    "eu-west-1",
			wantPathStyle: S3PathStyleOff,
		},
		{
			name:          "r2",
			cfg:           S3Config{Endpoint: "acct123.r2.cloudflarestorage.com", Bucket: "b"},
			wantRegion:    "auto",
			wantPathStyle: S3PathStyleOff,
		},
		{
			name:          "minio",
			cfg:           S3Config{Endpoint: "minio.local:9000", Bucket: "b"},
			wantRegion:    "us-east-1",
			wantPathStyle: S3PathStyleOn,
		},
		{
			name:          "explicit_override",
			cfg:           S3Config{Endpoint: "minio.local:9000", Bucket: "b", Region: "eu-central-1", PathStyle: S3PathStyleOff},
			wantRegion:    "eu-central-1",
			wantPathStyle: S3PathStyleOff,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolveS3Config(tc.cfg)
			if err != nil {
				t.Fatalf("ResolveS3Config: %v", err)
			}
			if got.Region != tc.wantRegion {
				t.Errorf("region = %q, want %q", got.Region, tc.wantRegion)
			}
			if got.PathStyle != tc.wantPathStyle {
				t.Errorf("path_style = %q, want %q", got.PathStyle, tc.wantPathStyle)
			}
		})
	}
}

// T-06-03-8
// FR-052 AC1
func TestS3Config_DefaultURLModePresigned(t *testing.T) {
	testkit.NoNetwork(t)

	got, err := ResolveS3Config(S3Config{Endpoint: "minio.local:9000", Bucket: "media"})
	if err != nil {
		t.Fatalf("ResolveS3Config: %v", err)
	}
	if got.URLMode != S3URLModePresigned {
		t.Errorf("URLMode = %q, want %q", got.URLMode, S3URLModePresigned)
	}
}
