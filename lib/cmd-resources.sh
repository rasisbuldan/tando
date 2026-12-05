# lib/cmd-resources.sh: `tando resources [key=value ...] [-a app] [-H host]`: the live release's
# memory, worker memory, tasks and cpu, shown, or changed without a new release (tando-agent
# resources: checked like a deploy's settings, memory admission included; the app restarts and an
# app that does not come back healthy gets its old limits back). The next deploy takes tando.conf's
# values again, so the same values belong there. bash 3.2.

cmd_resources() {
  local i=1 a kvs=() k
  while [ "$i" -lt "${#ARGS[@]}" ]; do
    a=${ARGS[$i]}
    case $a in
      memory=*|tasks=*|cpu=*|worker.*.memory=*) kvs[${#kvs[@]}]=$a;;
      *=*) usage_err "unknown resource: ${a%%=*} (memory, worker.<name>.memory, tasks, cpu)" resources;;
      *) usage_err "resources: key=value only (the app: -a app)" resources;;
    esac
    i=$((i + 1))
  done
  resolve 1
  [ -z "${DEPLOY_KEY:-}" ] || die "tando resources needs the admin's login, not a deploy key"
  if [ ${#kvs[@]} -gt 0 ]; then
    agent_wait sudo resources "$APP" "${kvs[@]}" < /dev/null > "$TMPD/o" || bail 1
    pg_phase done
  else
    agent sudo resources "$APP" < /dev/null > "$TMPD/o"
  fi
  kv_read "$TMPD/o" changed restarted memory memory_effective tasks cpu caps_mb caps_limit_mb
  ui_box_open "resources $APP" "$HOST"
  ui_kv memory "$K_memory$( [ "$K_memory" = default ] && printf ' (%s)' "$K_memory_effective")"
  while IFS= read -r a; do
    k=${a%%=*}
    case $k in worker.*.memory) ui_kv "$k" "${a#*=}";; esac
  done < "$TMPD/o"
  ui_kv tasks "$K_tasks"
  ui_kv cpu "$K_cpu"
  ui_kv caps "${K_caps_mb:-?} MB of ${K_caps_limit_mb:-?} MB (every app's memory caps, as admission counts them)"
  ui_box_close
  case ${K_changed:-}:${K_restarted:-} in
    1:1) note "$APP restarted with these limits";;
    1:0) note "$APP is stopped: it starts with these limits";;
    0:*) note "nothing changed";;
  esac
  if [ "${K_changed:-}" = 1 ]; then
    note "the next deploy takes tando.conf's values: put the same there:"
    for a in ${kvs[@]+"${kvs[@]}"}; do
      case ${a#*=} in default) note "  remove ${a%%=*}";; *) note "  ${a%%=*} = ${a#*=}";; esac
    done
  fi
  return 0
}
