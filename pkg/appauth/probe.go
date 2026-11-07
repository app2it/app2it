package appauth

import (
	"strconv"
	"time"
)

// The deployer's first request after a release must reach a protected host
// without an identity (D86). edge.js accepts this cookie for at most two
// minutes and forwards the request anonymously.
const (
	ProbeCookieName = "__Host-app2it-probe"
	ProbeTokenTTL   = time.Minute
)

// ProbeToken is "<expiry>.<mac of 'probe|<host>|<expiry>'>", sealed with the
// current seal key.
func ProbeToken(keys SealKeys, host string, exp time.Time) string {
	e := strconv.FormatInt(exp.Unix(), 10)
	return e + "." + mac(keys.Current, "probe|"+host+"|"+e)
}
