# shellcheck shell=bash
# help: mcp [--hosts a,b] [--apps host/app,...] [--read-only]   the MCP server for AI agents, on stdio (the add-on: tando addon install mcp)
# help: mcp init [--force] | check | grant <host>[/<app>] <grant>[,...] | audit [-n N]   what an agent may read and do (~/.config/tando/mcp.conf)
# help: mcp approve | unlock <host>/<app>   approve a write an agent asked for; lift a lock after failed deploys
#
# lib/cmd-mcp.sh: `tando mcp` runs tando-mcp (the add-on) with this tando as its CLI. An MCP
# client starts it as {"command": "tando", "args": ["mcp"]}: stdout is the protocol from the first
# byte, so nothing here prints there before the exec. The policy is ~/.config/tando/mcp.conf
# (never TANDO_CONFIG_DIR): init writes it (servers with status, apps with logs), grant changes it
# at a terminal, check prints it with what is inactive, audit shows the local audit log. bash 3.2.

cmd_mcp() {
  local bin=$HOME/.local/lib/tando-mcp/current/tando-mcp a
  [ -x "$bin" ] || bin=$(command -v tando-mcp 2> /dev/null) || bin=""
  [ -n "$bin" ] && [ -x "$bin" ] || die "the MCP add-on is not installed. Install it: tando addon install mcp"
  # only the add-on's own arguments: -a, -H, --json, --yes, --force before the command mean nothing here
  for a in "$@"; do
    case $a in -a|-H|--json|--yes) die "mcp: $a is not an option of tando mcp (tando mcp --help)";; esac
  done
  exec "$bin" --tando "$TANDO_HOME/bin/tando" "$@"
}
