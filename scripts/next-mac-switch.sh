#!/bin/bash
# Called only by the main-branch Mac workflow after its local approval check.
set -euo pipefail
umask 077
exec python3.12 -IB "$(dirname "$0")/next-mac-switch.py" "$@"
