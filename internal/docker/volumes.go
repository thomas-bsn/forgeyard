package docker

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
)

// The names of the apps' volumes, which the agent mounts and the server asks to back up.

// VolumeKey names a path of a container in a volume's name, a tag or a URL: readable, and unique per path.
func VolumeKey(path string) string {
	var slug strings.Builder
	for _, r := range strings.ToLower(strings.Trim(path, "/")) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			slug.WriteRune(r)
		} else if s := slug.String(); s != "" && !strings.HasSuffix(s, "-") {
			slug.WriteByte('-')
		}
	}
	s := strings.Trim(slug.String(), "-")
	if len(s) > 40 {
		s = s[:40]
	}
	sum := sha256.Sum256([]byte(path))
	return s + "-" + hex.EncodeToString(sum[:3])
}

// AppVolume is the Docker volume of an app's path.
func AppVolume(appID int64, path string) string {
	return "forgeyard-app-" + strconv.FormatInt(appID, 10) + "-" + VolumeKey(path)
}

// SandboxVolume keeps a sandbox's /root across redeployments; it goes with the app.
func SandboxVolume(appID int64) string {
	return "forgeyard-sandbox-" + strconv.FormatInt(appID, 10)
}
