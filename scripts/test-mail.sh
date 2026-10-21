#!/bin/sh
# Read test inboxes received by infra/test-mail (SES -> S3).
#
#   scripts/test-mail.sh                  list the 20 newest messages
#   scripts/test-mail.sh viewer@apps.example.com  print the newest message for that address
#   scripts/test-mail.sh viewer@apps.example.com --links   print only its https links
#
# TEST_MAIL_BUCKET overrides the bucket from the module's Terraform output.
set -eu
cd "$(dirname "$0")/../infra/test-mail"
bucket="${TEST_MAIL_BUCKET:-$(terraform output -raw bucket)}"
keys=$(aws s3api list-objects-v2 --bucket "$bucket" --prefix inbox/ \
  --query 'reverse(sort_by(Contents || `[]`, &LastModified))[:200].Key' --output text | tr '\t' '\n' | grep -v '^None$' || true)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

if [ $# -eq 0 ]; then
  for key in $(printf '%s\n' "$keys" | head -20); do
    aws s3 cp --quiet "s3://$bucket/$key" "$tmp/m"
    python3 -I - "$tmp/m" <<'PY'
import email, sys
from email import policy
m = email.message_from_binary_file(open(sys.argv[1], 'rb'), policy=policy.default)
print(f"{m['Date']}  to {m['To']}  from {m['From']}\n    {m['Subject']}")
PY
  done
  exit 0
fi

address=$(printf '%s' "$1" | tr 'A-Z' 'a-z')
for key in $keys; do
  aws s3 cp --quiet "s3://$bucket/$key" "$tmp/m"
  if python3 -I - "$tmp/m" "$address" "${2:-}" <<'PY'
import email, re, sys
from email import policy
m = email.message_from_binary_file(open(sys.argv[1], 'rb'), policy=policy.default)
targets = ' '.join(str(m.get_all(h, [])) for h in ('To', 'Cc', 'Delivered-To', 'X-Original-To')).lower()
if sys.argv[2] not in targets:
    sys.exit(1)
part = m.get_body(preferencelist=('plain', 'html'))
body = part.get_content() if part else ''
if sys.argv[3] == '--links':
    print('\n'.join(dict.fromkeys(re.findall(r'https://[^\s"\'<>)]+', body))))
else:
    print(f"Date: {m['Date']}\nFrom: {m['From']}\nTo: {m['To']}\nSubject: {m['Subject']}\n\n{body}")
PY
  then exit 0; fi
done
echo "No message for $address in the 200 newest." >&2
exit 1
