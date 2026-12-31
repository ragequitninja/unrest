package dest

import "testing"

func TestLasting(t *testing.T) {
	for why, want := range map[string]bool{
		"the access key was refused":                                  true,
		"signing in as backup was refused":                            true,
		"the fingerprint of nas.lan has changed since it was trusted": true,
		"the certificate of minio.lan isn't from a known authority":   true,
		"the backups that were there are gone":                        true,
		"its recovery key doesn't open the backup there":              true,
		"the extra options didn't work: unknown flag":                 true,
		"there's no answer from s3.eu-central-003.backblazeb2.com":    false,
		"the address nas.lan can't be found":                          false,
		"nothing answers at nas.lan on port 22":                       false,
		"it can't be reached":                                         false,
	} {
		if Lasting(why) != want {
			t.Errorf("%q: %v", why, !want)
		}
	}
}
