#!/bin/bash
# Reviewed root-only installer. Arguments contain release identity and secret ARN,
# never credential values. Invoke through cloud-init/SSM on Amazon Linux arm64.
set -euo pipefail
if [[ $# != 3 || $EUID != 0 ]]; then
  echo 'Usage (root): install-control-plane.sh s3://bucket/release.tar.gz sha256 config-secret-arn' >&2
  exit 1
fi
release_uri=$1
release_digest=$2
config_secret=$3
if [[ ! $release_uri =~ ^s3:// || ! $release_digest =~ ^[a-f0-9]{64}$ || ! $config_secret =~ ^arn:aws:secretsmanager: ]]; then
  echo 'Invalid release URI, checksum, or configuration secret ARN' >&2
  exit 1
fi
dnf install -y docker python3 dnf-plugins-core
# Amazon Linux 2023 ships AWS CLI v2 (package awscli-2); install only if absent.
command -v aws >/dev/null || dnf install -y awscli-2
systemctl enable --now docker
# BEGIN earlier-names move
# A host installed before the rename has appit users, folders and services.
# Rename the users with their home folders (keeping UIDs, so every file keeps
# its owner), move the releases, and remove the old units and scripts. Each
# step is safe to rerun.
earlier=appit
for unit in "$earlier-control-plane.service" "$earlier-git-server.service" "$earlier-os-patch.timer" "$earlier-build-network.service"; do
  if [[ -e /etc/systemd/system/$unit ]]; then
    systemctl disable --now "$unit" || true
    rm -f "/etc/systemd/system/$unit"
  fi
done
rm -f "/etc/systemd/system/$earlier-os-patch.service" "/usr/local/sbin/$earlier-build-network" "/usr/local/sbin/$earlier-os-patch"
earlier_chain=${earlier^^}-BUILD-EGRESS
if iptables -n -L "$earlier_chain" >/dev/null 2>&1; then
  while iptables -D DOCKER-USER -i docker0 -j "$earlier_chain" 2>/dev/null; do :; done
  iptables -F "$earlier_chain"
  iptables -X "$earlier_chain"
fi
for suffix in '' -git; do
  if id "$earlier$suffix" >/dev/null 2>&1 && ! id "app2it$suffix" >/dev/null 2>&1; then
    usermod -l "app2it$suffix" -d "/var/lib/app2it$suffix" -m "$earlier$suffix"
  fi
  if getent group "$earlier$suffix" >/dev/null && ! getent group "app2it$suffix" >/dev/null; then
    groupmod -n "app2it$suffix" "$earlier$suffix"
  fi
done
if [[ -d /opt/$earlier && ! -e /opt/app2it ]]; then
  mv "/opt/$earlier" /opt/app2it
  rm -f /opt/app2it/current
fi
rm -rf "/etc/$earlier"
systemctl daemon-reload
# END earlier-names move
if ! id app2it >/dev/null 2>&1; then
  useradd --system --create-home --home-dir /var/lib/app2it --shell /sbin/nologin app2it
fi
usermod -a -G docker app2it
# The internet-facing git server parses untrusted packfiles, so it runs as its
# own user outside the docker group (docker access is root on this host).
if ! id app2it-git >/dev/null 2>&1; then
  useradd --system --create-home --home-dir /var/lib/app2it-git --shell /sbin/nologin app2it-git
fi
install -d -m 0755 /opt/app2it/releases
install -d -m 0700 /etc/app2it
install -d -o app2it -g app2it -m 0700 /var/lib/app2it/builds
install -d -o app2it-git -g app2it-git -m 0700 /var/lib/app2it-git/repos
# Build containers must not reach host IAM credentials, loopback, VPC tenant
# databases, or internal daemon endpoints. Outbound public package downloads work.
cat > /usr/local/sbin/app2it-build-network <<'RULES'
#!/bin/bash
set -euo pipefail
iptables -N APP2IT-BUILD-EGRESS 2>/dev/null || true
iptables -F APP2IT-BUILD-EGRESS
# Keep Amazon-provided DNS available without opening other private services.
resolver=$(python3 - <<'DNS'
from pathlib import Path
import ipaddress
# Amazon Linux 2023 uses systemd-resolved: /etc/resolv.conf names only the
# 127.0.0.53 stub, and Docker hands containers the upstream file instead.
found = None
for source in ('/run/systemd/resolve/resolv.conf', '/etc/resolv.conf'):
    path = Path(source)
    if found or not path.exists():
        continue
    for line in path.read_text().splitlines():
        fields = line.split()
        if len(fields) == 2 and fields[0] == 'nameserver':
            address = ipaddress.ip_address(fields[1])
            if address.version == 4 and not address.is_loopback:
                found = address
                break
if found:
    print(found)
DNS
)
if [[ -n $resolver ]]; then
  iptables -A APP2IT-BUILD-EGRESS -d "$resolver" -p udp --dport 53 -j RETURN
  iptables -A APP2IT-BUILD-EGRESS -d "$resolver" -p tcp --dport 53 -j RETURN
fi
for network in 169.254.0.0/16 10.0.0.0/8 172.16.0.0/12 192.168.0.0/16; do
  iptables -A APP2IT-BUILD-EGRESS -d "$network" -j REJECT
done
iptables -C DOCKER-USER -i docker0 -j APP2IT-BUILD-EGRESS 2>/dev/null || iptables -I DOCKER-USER -i docker0 -j APP2IT-BUILD-EGRESS
# Traffic terminating on the host uses INPUT rather than the forwarding chain.
iptables -C INPUT -i docker0 -m conntrack --ctstate NEW -j REJECT 2>/dev/null || iptables -I INPUT -i docker0 -m conntrack --ctstate NEW -j REJECT

RULES
chmod 0755 /usr/local/sbin/app2it-build-network
cat > /etc/systemd/system/app2it-build-network.service <<'UNIT'
[Unit]
Description=Restrict app2it build container network access
Requires=docker.service
After=docker.service
Before=app2it-control-plane.service
[Service]
Type=oneshot
ExecStart=/usr/local/sbin/app2it-build-network
RemainAfterExit=yes
[Install]
WantedBy=multi-user.target
UNIT
# Digest and member validation precede extraction of the trusted release.
working_dir=$(mktemp -d)
trap 'rm -rf "$working_dir"' EXIT
aws s3 cp "$release_uri" "$working_dir/release.tar.gz" --only-show-errors
python3 - "$working_dir/release.tar.gz" "$release_digest" "/opt/app2it/releases/$release_digest" <<'PY'
import hashlib
import os
from pathlib import Path
import sys
import tarfile
artifact, expected, destination = sys.argv[1:]
if hashlib.sha256(Path(artifact).read_bytes()).hexdigest() != expected:
    raise SystemExit('Release checksum mismatch')
with tarfile.open(artifact, 'r:gz') as archive:
    members = archive.getmembers()
    if {member.name for member in members} not in ({'control-plane', 'git-server', 'SHA256SUMS'}, {'control-plane', 'git-server', 'gitleaks', 'SHA256SUMS'}) or len(members) != len({member.name for member in members}):
        raise SystemExit('Unexpected release members')
    if any(not member.isfile() or member.size > 128 * 1024 * 1024 for member in members):
        raise SystemExit('Unsafe release member')
    root = Path(destination)
    root.mkdir(mode=0o755, parents=True, exist_ok=True)
    for member in members:
        # Replace by rename: rerunning the running release must not write into a
        # busy executable (ETXTBSY), and readers never see a partial file.
        target = root / member.name
        staged = root / ('.' + member.name + '.new')
        staged.write_bytes(archive.extractfile(member).read())
        staged.chmod(0o755 if member.name != 'SHA256SUMS' else 0o644)
        os.replace(staged, target)
    for line in (root / 'SHA256SUMS').read_text().splitlines():
        checksum, name = line.split('  ', 1)
        if name not in {'control-plane', 'git-server', 'gitleaks'} or hashlib.sha256((root / name).read_bytes()).hexdigest() != checksum:
            raise SystemExit('Binary checksum mismatch')
PY
# The config secret is written by cmd/host-config. The control plane's
# ExecStartPre gives its metadata database to the dedicated DATABASE_URL role
# (using the Aurora master secret) and migrates it before every start.
# Fetch without logging token/password values; materialize root-readable systemd
# EnvironmentFiles. Secrets Manager value must hold daemon-specific string maps.
python3 - "$config_secret" <<'PY'
import json
import os
from pathlib import Path
import re
import subprocess
import sys
raw = subprocess.check_output(['aws', 'secretsmanager', 'get-secret-value', '--secret-id', sys.argv[1], '--query', 'SecretString', '--output', 'text'])
config = json.loads(raw)
for daemon in ('control-plane', 'git-server'):
    values = config[daemon]
    if not isinstance(values, dict):
        raise SystemExit('Invalid daemon configuration')
    internal_token = values.get('APP2IT_INTERNAL_TOKEN') or ''
    required = set()
    if daemon == 'git-server':
        required |= {'GIT_BACKUP_BUCKET', 'AWS_REGION'}
        if values.get('GIT_REPOS_ROOT') != '/var/lib/app2it-git/repos':
            raise SystemExit('Hosted git-server must use /var/lib/app2it-git/repos')
        if values.get('APP_ENV') != 'production':
            raise SystemExit('Hosted git-server configuration has unsafe defaults')
    if daemon == 'control-plane':
        required |= {'DATABASE_URL', 'SECRETS_KMS_KEY_ID', 'AWS_EXECUTION_ROLE_ARN', 'AWS_ARTIFACT_BUCKET', 'AURORA_MASTER_SECRET_ARN', 'TENANT_DB_HOST'}
        expected = {'APP_ENV': 'production', 'STORE_DRIVER': 'postgres', 'DEPLOYER': 'lambdaweb', 'ARTIFACT_STORE': 's3', 'BUILD_CONCURRENCY': '1'}
        if values.get('BUILD_EXECUTOR') not in ('container', 'ec2'):
            raise SystemExit('Hosted builds must use container or ec2')
        if values.get('BUILD_EXECUTOR') == 'ec2':
            required |= {'BUILD_EC2_INSTALLATION', 'BUILD_EC2_AMI', 'BUILD_EC2_INSTANCE_TYPE', 'BUILD_EC2_SUBNET_ID', 'BUILD_EC2_SECURITY_GROUP_ID', 'BUILD_EC2_DISK_GIB', 'BUILD_EC2_PROXY_URL'}
        if any(values.get(key) != value for key, value in expected.items()):
            raise SystemExit('Hosted control-plane configuration has unsafe defaults')
    if any(not values.get(key) for key in required) or len(internal_token) < 32:
        raise SystemExit('Hosted daemon configuration is incomplete')
    lines = []
    for name, value in values.items():
        if not re.fullmatch('[A-Z_][A-Z0-9_]*', name) or not isinstance(value, str) or any(c in value for c in '\r\n\x00'):
            raise SystemExit('Invalid environment entry')
        # systemd EnvironmentFile syntax is KEY="value" with \\ and \" escapes;
        # a fully quoted "KEY=value" line is rejected and logged verbatim.
        escaped = value.replace('\\', '\\\\').replace('"', '\\"')
        lines.append(name + '="' + escaped + '"\n')
    path = Path('/etc/app2it/' + daemon + '.env')
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, 'w') as output:
        output.writelines(lines)
    path.chmod(0o600)
PY
ln -sfn "/opt/app2it/releases/$release_digest" /opt/app2it/current
for daemon in control-plane git-server; do
  user=app2it
  [[ $daemon == git-server ]] && user=app2it-git
  cat > "/etc/systemd/system/app2it-$daemon.service" <<UNIT
[Unit]
Description=app2it $daemon
After=network-online.target docker.service app2it-build-network.service
Wants=network-online.target
Requires=app2it-build-network.service
[Service]
User=$user
Group=$user
EnvironmentFile=/etc/app2it/$daemon.env
WorkingDirectory=/var/lib/$user
$( [[ $daemon == control-plane ]] && echo 'ExecStartPre=/opt/app2it/current/control-plane init-metadata' )
$( [[ $daemon == git-server ]] && echo 'PrivateTmp=true' )
ExecStart=/opt/app2it/current/$daemon
Restart=on-failure
RestartSec=5
TimeoutStopSec=100
UMask=0077
NoNewPrivileges=true
ProtectSystem=full
ProtectHome=true
[Install]
WantedBy=multi-user.target
UNIT
done
# Weekly OS security patching. The host is long-lived and Terraform never
# replaces it, so it upgrades to the latest Amazon Linux release and reboots
# only when a kernel or core library needs it. Daemons start again at boot.
cat > /usr/local/sbin/app2it-os-patch <<'PATCH'
#!/bin/bash
set -euo pipefail
dnf -y --releasever=latest upgrade
# A missing plugin also exits 1; refuse rather than reboot every week.
rpm -q dnf-plugins-core >/dev/null || { echo 'app2it-os-patch: dnf-plugins-core missing' >&2; exit 1; }
if ! dnf needs-restarting -r >/dev/null; then
  echo 'app2it-os-patch: rebooting to load updated packages'
  systemctl reboot
fi
PATCH
chmod 0755 /usr/local/sbin/app2it-os-patch
cat > /etc/systemd/system/app2it-os-patch.service <<'UNIT'
[Unit]
Description=app2it weekly OS security patching
After=network-online.target
Wants=network-online.target
[Service]
Type=oneshot
ExecStart=/usr/local/sbin/app2it-os-patch
UNIT
cat > /etc/systemd/system/app2it-os-patch.timer <<'UNIT'
[Unit]
Description=app2it weekly OS security patching
[Timer]
OnCalendar=Sun *-*-* 10:00:00 UTC
RandomizedDelaySec=30m
[Install]
WantedBy=timers.target
UNIT
systemctl daemon-reload
systemctl enable --now app2it-build-network.service
systemctl enable --now app2it-os-patch.timer
systemctl enable app2it-git-server.service app2it-control-plane.service
systemctl restart app2it-git-server.service app2it-control-plane.service
