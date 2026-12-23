package webeditor

// guestRoot holds the VS Code CLI and the server it downloads (about 610 MB).
// It is outside the home so a reset that preserves the whole home does not
// carry re-downloadable files through the workstation. The user's own
// extensions and settings stay in ~/.vscode-server.
const guestRoot = "/var/lib/sandbar/vscode"

// installScript puts the VS Code CLI at $1/code unless a working one is there.
//
// It is a FIXED, LITERAL string, as runScript is: values arrive as positional
// arguments expanded inside double quotes, never as shell text.
//
// Any other `code` on PATH is ignored, because it may be a desktop launcher
// with no serve-web. The download goes to a temporary directory beside its
// destination, so the final step is a rename on one filesystem and an
// interrupted download can never be mistaken for an install.
//
// `sudo -n` because nobody is there to answer a password prompt.
const installScript = `root=$1
bin=$root/code
"$bin" --version >/dev/null 2>&1 && exit 0

fail() { echo "sandbar: $*" >&2; exit 1; }

machine=$(uname -m)
case $machine in
  x86_64) os=cli-alpine-x64 ;;
  aarch64|arm64) os=cli-alpine-arm64 ;;
  *) fail "Microsoft publishes no VS Code CLI for this VM's architecture ($machine)" ;;
esac

if [ ! -d "$root" ] || [ ! -O "$root" ]; then
  sudo -n install -d -m 0755 -o "$(id -u)" -g "$(id -g)" "$root" || fail "could not create $root"
fi

tmp=
trap '[ -z "$tmp" ] || rm -rf "$tmp"' EXIT
trap 'exit 1' HUP INT TERM
tmp=$(mktemp -d "$root/.install.XXXXXX") || fail "could not create a temporary directory in $root"

curl --proto '=https' --proto-redir '=https' -fsSL --connect-timeout 30 --max-time 540 \
  -o "$tmp/cli.tar.gz" "https://code.visualstudio.com/sha/download?build=stable&os=$os" ||
  fail "could not download the VS Code CLI"
tar -xzf "$tmp/cli.tar.gz" -C "$tmp" code || fail "could not unpack the VS Code CLI"
"$tmp/code" --version >/dev/null || fail "the downloaded VS Code CLI does not run"
mv -f "$tmp/code" "$bin" || fail "could not install the VS Code CLI"
`

// runScript runs one server from the CLI under $1 until its stdin ends.
//
// The first line of stdin is the connection token, so it is never in a process
// argument list. The rest of stdin carries nothing: its END is the stop
// signal. That one signal covers a clean stop, a dropped connection and a
// killed sandbar, none of which could be relied on to run a cleanup command.
//
// Signalling the process GROUP is what makes the stop complete: `code` starts
// code-server and node children, and a TERM to `code` alone leaves them
// running. setsid makes the server's PID its group ID, provided it does not
// fork, which it does only when it already leads a group. A background job
// leads one only under job control, hence `set +m`.
//
// The shell itself sits in `wait`, which both a trapped signal and the
// server's own exit interrupt, so neither has to be polled for. The stdin
// watcher is a `read` loop rather than a `cat`, because killing a subshell
// would leave its cat behind holding the connection open.
//
// umask is narrowed for the token file only. The server inherits this shell's
// umask, and files the user creates in the editor must get their usual modes.
//
// `kill -TERM -PID`, without `--`: dash rejects `kill -TERM -- -PID`.
const runScript = `set +m
root=$1
dir=
server=
watcher=

alive() { kill -0 "-$server" 2>/dev/null || kill -0 "$server" 2>/dev/null; }
signal() { kill "-$1" "-$server" 2>/dev/null || kill "-$1" "$server" 2>/dev/null; }
gone_within() {
  n=$1
  while alive; do
    [ "$n" -gt 0 ] || return 1
    n=$((n - 1))
    sleep 0.1
  done
}
cleanup() {
  trap '' HUP INT TERM USR1
  # A signal can land between starting the server and recording its PID.
  [ -n "$server" ] || server=$!
  if [ -n "$server" ]; then
    signal TERM
    gone_within 30 || { signal KILL; gone_within 20; }
  fi
  [ -z "$watcher" ] || kill "$watcher" 2>/dev/null
  [ -z "$dir" ] || rm -rf "$dir"
}
trap cleanup EXIT
trap 'exit 143' HUP INT TERM
trap 'exit 0' USR1

IFS= read -r token && [ -n "$token" ] || { echo "sandbar: no connection token received" >&2; exit 1; }
dir=$(mktemp -d "${TMPDIR:-/tmp}/sandbar-vscode.XXXXXX") || exit 1
(umask 077; printf %s "$token" > "$dir/token") || exit 1
token=
cd || exit 1

exec 3<&0
setsid "$root/code" serve-web --cli-data-dir "$root/data" --accept-server-license-terms \
  --connection-token-file "$dir/token" --host 127.0.0.1 --port 0 </dev/null 3<&- &
server=$!
{ while read -r _; do :; done; kill -USR1 $$; } <&3 3<&- &
watcher=$!
exec 3<&-

wait "$server"
`
