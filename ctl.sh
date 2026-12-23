#!/usr/bin/env bash
set -euo pipefail

LABEL="com.cnr.apple-spyder"
PLIST="/Library/LaunchDaemons/${LABEL}.plist"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BIN="${SCRIPT_DIR}/apple-spyder"
CONFIG="${SCRIPT_DIR}/config.json"
RUN_USER="${APPLE_SPYDER_USER:-$(stat -f '%Su' "${SCRIPT_DIR}")}"
RUN_GROUP="${APPLE_SPYDER_GROUP:-$(stat -f '%Sg' "${SCRIPT_DIR}")}"
USER_HOME="$(dscl . -read "/Users/${RUN_USER}" NFSHomeDirectory | awk '{print $2}')"
LOG_DIR="${USER_HOME}/Library/Logs"
OUT_LOG="${LOG_DIR}/apple-spyder.out.log"
ERR_LOG="${LOG_DIR}/apple-spyder.err.log"
HEALTH_URL="${APPLE_SPYDER_HEALTH_URL:-http://127.0.0.1:8888/health}"
CHECK_URL="${APPLE_SPYDER_CHECK_URL:-http://127.0.0.1:8888/apple-spyder/software-release}"

usage() {
  cat <<EOF
Usage: ./ctl.sh <command>

Commands:
  status      Show launchd status, PID, and /health response
  start       Start (bootstrap) the LaunchDaemon
  stop        Stop (bootout) the LaunchDaemon
  restart     Restart the LaunchDaemon and verify /health
  logs        Follow stdout logs (Ctrl-C to exit)
  logs-tail   Show last 50 lines of stdout and stderr logs
  check       Trigger an immediate Apple RSS check
  sync        Sync Apple RSS into state silently (no notifications)
  install     Install and start ${PLIST}
  uninstall   Stop and remove ${PLIST}
EOF
}

cmd_install() {
  mkdir -p "${LOG_DIR}"
  cat <<EOF | sudo tee "${PLIST}" >/dev/null
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>${LABEL}</string>
  <key>UserName</key>
  <string>${RUN_USER}</string>
  <key>GroupName</key>
  <string>${RUN_GROUP}</string>
  <key>WorkingDirectory</key>
  <string>${SCRIPT_DIR}</string>
  <key>ProgramArguments</key>
  <array>
    <string>${BIN}</string>
    <string>-config</string>
    <string>${CONFIG}</string>
  </array>
  <key>EnvironmentVariables</key>
  <dict>
    <key>HOME</key>
    <string>${USER_HOME}</string>
    <key>PATH</key>
    <string>/usr/bin:/bin:/usr/sbin:/sbin</string>
    <key>APPLE_SPYDER_KEYCHAIN</key>
    <string>/Library/Keychains/System.keychain</string>
  </dict>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>ThrottleInterval</key>
  <integer>10</integer>
  <key>StandardOutPath</key>
  <string>${OUT_LOG}</string>
  <key>StandardErrorPath</key>
  <string>${ERR_LOG}</string>
</dict>
</plist>
EOF
  sudo chown root:wheel "${PLIST}"
  sudo chmod 644 "${PLIST}"
  plutil -lint "${PLIST}"
  sudo launchctl bootout "system/${LABEL}" 2>/dev/null || true
  sudo launchctl bootstrap system "${PLIST}"
  sleep 2
  cmd_status
}

cmd_uninstall() {
  sudo launchctl bootout "system/${LABEL}" 2>/dev/null || true
  sudo rm -f "${PLIST}"
  echo "Removed ${PLIST}"
}

cmd_start() {
  if [[ ! -f "${PLIST}" ]]; then
    echo "Plist not found at ${PLIST}; run './ctl.sh install' first." >&2
    exit 1
  fi
  sudo launchctl bootstrap system "${PLIST}" 2>/dev/null || sudo launchctl kickstart "system/${LABEL}"
  sleep 1
  cmd_status
}

cmd_stop() {
  sudo launchctl bootout "system/${LABEL}" 2>/dev/null || true
  echo "Stopped ${LABEL}"
}

cmd_restart() {
  sudo launchctl kickstart -k "system/${LABEL}"
  sleep 2
  cmd_status
}

cmd_status() {
  echo "=== launchd (${LABEL}) ==="
  sudo launchctl print "system/${LABEL}" 2>/dev/null | grep -E 'state =|pid =|last exit code' || echo "not loaded"
  echo "=== /health ==="
  curl -fsS "${HEALTH_URL}" 2>/dev/null && echo "" || echo "unreachable (${HEALTH_URL})"
}

cmd_logs() {
  tail -n 50 -f "${OUT_LOG}" "${ERR_LOG}"
}

cmd_logs_tail() {
  tail -n 50 "${OUT_LOG}" "${ERR_LOG}"
}

cmd_check() {
  curl -fsS -X POST "${CHECK_URL}"
  echo ""
}

cmd_sync() {
  curl -fsS -X POST "${CHECK_URL}?sync_only=true"
  echo ""
}

case "${1:-}" in
  status)    cmd_status ;;
  start)     cmd_start ;;
  stop)      cmd_stop ;;
  restart)   cmd_restart ;;
  logs)      cmd_logs ;;
  logs-tail) cmd_logs_tail ;;
  check)     cmd_check ;;
  sync)      cmd_sync ;;
  install)   cmd_install ;;
  uninstall) cmd_uninstall ;;
  *)         usage; exit 1 ;;
esac
