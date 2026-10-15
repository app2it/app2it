package dbprov

import _ "embed"

// RDSCABundle is the Amazon RDS global certificate bundle, fetched from
// https://truststore.pki.rds.amazonaws.com/global/global-bundle.pem on
// October 14, 2026. Releases ship it so tenant clients can verify Aurora's
// certificate: Node's pg treats sslmode=require as full verification, and
// the RDS authorities are not in Node's default trust store.
//
//go:embed rds-global-bundle.pem
var RDSCABundle []byte
