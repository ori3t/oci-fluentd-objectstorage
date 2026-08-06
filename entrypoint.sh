#!/bin/sh
set -eu

# Kubernetes names container log files as
# <pod>_<namespace>_<container>-<container-id>.log. Construct a target glob
# from separately managed parameters unless an explicit glob was supplied.
if [ -z "${FLUENTD_LOG_GLOB:-}" ]; then
  if [ -n "${FLUENTD_LOG_NAMESPACE:-}" ] && \
     [ -n "${FLUENTD_LOG_CONTAINER:-}" ]; then
    export FLUENTD_LOG_GLOB="/var/log/containers/*_${FLUENTD_LOG_NAMESPACE}_${FLUENTD_LOG_CONTAINER}-*.log"
  else
    echo "set FLUENTD_LOG_GLOB or both FLUENTD_LOG_NAMESPACE and FLUENTD_LOG_CONTAINER" >&2
    exit 1
  fi
fi

if [ "$#" -eq 0 ] || [ "${1#-}" != "$1" ]; then set -- fluentd "$@"; fi
if [ "$1" = fluentd ]; then
  set -- "$@" --config /fluentd/etc/fluent.conf --plugin /fluentd/plugins
fi
exec "$@"
