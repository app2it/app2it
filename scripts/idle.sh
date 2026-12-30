#!/bin/bash
# Stop an installation between uses, or start it again, to save the host's and
# the database's compute cost. While stopped, apps and the API are down; the
# load balancer, NAT gateway, endpoints and storage still cost money.
#
#   APP2IT_ENV=demo scripts/idle.sh status
#   APP2IT_ENV=demo scripts/idle.sh stop     # host first, then the database
#   APP2IT_ENV=demo scripts/idle.sh start    # database first, then the host
#
# Use a profile that may stop and start the host (ec2:StopInstances and
# ec2:StartInstances on it), such as an administrator's: the restricted
# installer can stop the database but not the host. AWS starts a stopped
# database again by itself after 7 days; stop it again if it's still idle.
set -euo pipefail

action=${1:-status}
env=${APP2IT_ENV:?set APP2IT_ENV, such as demo}
prefix=${APP2IT_STATE_PREFIX:-app2it}
region=${AWS_REGION:-us-east-1}
name=$prefix-$env
export AWS_REGION=$region

# The database is an Aurora cluster, or one instance (database_engine = "postgres").
if found=$(aws rds describe-db-instances --db-instance-identifier "$name-postgres" 2>&1); then
  database=$name-postgres
  kind=db-instance
elif [[ $found == *DBInstanceNotFound* ]]; then
  database=$name-aurora
  kind=db-cluster
else
  echo "$found" >&2
  exit 1
fi

instance=$(aws ec2 describe-instances \
  --filters "Name=tag:Name,Values=$name-control-plane" "Name=instance-state-name,Values=pending,running,stopping,stopped" \
  --query 'Reservations[].Instances[].InstanceId' --output text)
if [[ -z $instance || $instance == *[[:space:]]* ]]; then
  echo "expected one control-plane host named $name-control-plane, found: '${instance}'" >&2
  exit 1
fi

host_state() { aws ec2 describe-instances --instance-ids "$instance" --query 'Reservations[0].Instances[0].State.Name' --output text; }
db_state() {
  if [[ $kind == db-instance ]]; then
    aws rds describe-db-instances --db-instance-identifier "$database" --query 'DBInstances[0].DBInstanceStatus' --output text
  else
    aws rds describe-db-clusters --db-cluster-identifier "$database" --query 'DBClusters[0].Status' --output text
  fi
}

wait_db() {
  local want=$1
  for _ in $(seq 1 90); do
    [[ $(db_state) == "$want" ]] && return 0
    sleep 20
  done
  echo "database $database did not reach $want" >&2
  exit 1
}

case $action in
status)
  echo "host $instance: $(host_state)"
  echo "database $database: $(db_state)"
  ;;
stop)
  if [[ $(host_state) != stopped ]]; then
    aws ec2 stop-instances --instance-ids "$instance" >/dev/null
    aws ec2 wait instance-stopped --instance-ids "$instance"
  fi
  echo "host $instance: stopped"
  case $(db_state) in
  stopped) ;;
  available)
    aws rds "stop-$kind" "--$kind-identifier" "$database" >/dev/null
    wait_db stopped
    ;;
  *) echo "database $database is $(db_state); stop it once it's available" >&2; exit 1 ;;
  esac
  echo "database $database: stopped"
  ;;
start)
  case $(db_state) in
  available) ;;
  stopped)
    aws rds "start-$kind" "--$kind-identifier" "$database" >/dev/null
    wait_db available
    ;;
  *) wait_db available ;;
  esac
  echo "database $database: available"
  if [[ $(host_state) != running ]]; then
    aws ec2 start-instances --instance-ids "$instance" >/dev/null
    aws ec2 wait instance-running --instance-ids "$instance"
  fi
  echo "host $instance: running; the control plane is ready a minute or two after boot"
  ;;
*)
  echo "usage: APP2IT_ENV=<env> $0 status|stop|start" >&2
  exit 2
  ;;
esac
