#!/usr/bin/env bash
# Review the changes of a branch with Tarvik in a container.
# See README.md. Prints the path of the finished review to stdout.
set -euo pipefail

usage() {
    cat >&2 <<'EOF'
Usage: review.sh [options]
  --repo DIR       repository (default: current directory)
  --base REF       compare with this branch or commit (default: main)
  --head REF       review this branch or commit (default: HEAD)
  --task FILE      notes for the reviewer: focus, decisions already made
  --model NAME     model (default: LLM_MODEL)
  --config DIR     agent config directory (default: config/ next to this script)
  --image NAME     container image (default: localhost/tarvik-reviewer:latest)
  --env-file FILE  shell file with LLM_BASE_URL, LLM_MODEL and LLM_API_KEY
  --out DIR        directory for the results
EOF
}

note() { printf 'review.sh: %s\n' "$*" >&2; }
bad() { note "$*"; exit 2; }

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)
repo=.
base=main
head=HEAD
task=
model=
config=$here/config
image=localhost/tarvik-reviewer:latest
env_file=
out=

while [ $# -gt 0 ]; do
    case $1 in
        -h|--help) usage; exit 0 ;;
        --repo|--base|--head|--task|--model|--config|--image|--env-file|--out)
            [ $# -ge 2 ] && [ -n "$2" ] || bad "$1 needs a value"
            case $1 in
                --repo) repo=$2 ;;
                --base) base=$2 ;;
                --head) head=$2 ;;
                --task) task=$2 ;;
                --model) model=$2 ;;
                --config) config=$2 ;;
                --image) image=$2 ;;
                --env-file) env_file=$2 ;;
                --out) out=$2 ;;
            esac
            shift 2 ;;
        *) usage; bad "unknown option: $1" ;;
    esac
done

for tool in git podman perl; do
    command -v "$tool" >/dev/null || bad "$tool is not installed"
done
[ -d "$config" ] || bad "config directory not found: $config"
config=$(cd "$config" && pwd -P)
[ -z "$task" ] || [ -r "$task" ] || bad "cannot read the task file: $task"
if [ -n "$env_file" ]; then
    [ -r "$env_file" ] || bad "cannot read the env file: $env_file"
    case $env_file in */*) ;; *) env_file=./$env_file ;; esac
    set -a
    # shellcheck source=/dev/null
    . "$env_file"
    set +a
fi
[ -z "$model" ] || LLM_MODEL=$model
[ -n "${LLM_MODEL:-}" ] || bad "LLM_MODEL is not set"
[ -n "${LLM_API_KEY:-}" ] || bad "LLM_API_KEY is not set"
export LLM_MODEL LLM_API_KEY LLM_BASE_URL="${LLM_BASE_URL:-}" LLM_PROVIDER="${LLM_PROVIDER:-openai}"

repo=$(git -C "$repo" rev-parse --show-toplevel 2>/dev/null) || bad "not a Git repository"
resolve() { git -C "$repo" rev-parse --verify --quiet --end-of-options "$1^{commit}"; }
base_sha=$(resolve "$base") || bad "unknown base: $base"
head_sha=$(resolve "$head") || bad "unknown head: $head"
base_sha=$(git -C "$repo" merge-base "$base_sha" "$head_sha") || bad "$base and $head have no common commit"
if git -C "$repo" diff --quiet "$base_sha" "$head_sha"; then
    bad "no changes between $base and $head"
fi
if [ "$head_sha" = "$(resolve HEAD)" ] && [ -n "$(git -C "$repo" status --porcelain)" ]; then
    note "uncommitted changes are not reviewed"
fi

name=$(basename "$repo")
[ -n "$out" ] || out=${XDG_STATE_HOME:-$HOME/.local/state}/tarvik-review/$name-${head_sha:0:9}-$(date +%Y%m%d-%H%M%S)-$$
mkdir -p "$out"
out=$(cd "$out" && pwd -P)
: > "$out/findings.md"

# The agent works in a copy that has only the history up to the head commit.
copy=$(mktemp -d "${TMPDIR:-/tmp}/tarvik-review.XXXXXX")
copy=$(cd "$copy" && pwd -P)
cleanup() {
    chmod -R u+w "$copy" 2>/dev/null || true
    rm -rf "$copy"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
git -C "$copy" init -q
git -C "$copy" fetch -q "$repo" "$head_sha"
git -C "$copy" -c advice.detachedHead=false checkout -q "$head_sha"

{
    printf 'Review one change of the project "%s". The project is in /src.\n\n' "$name"
    printf 'Base: %s\nHead: %s (checked out)\n\n' "$base_sha" "$head_sha"
    # shellcheck disable=SC2016 # the backquotes are Markdown
    printf 'Show the change with `git diff %s...%s`. Changed files:\n\n' "$base_sha" "$head_sha"
    git -C "$repo" diff --stat=200 "$base_sha" "$head_sha"
    if [ -n "$task" ]; then
        printf '\n## Notes from the caller\n\n'
        cat "$task"
    fi
} > "$out/prompt.md"

# SELinux labels. Several reviews can share the config directory.
private='' shared=''
if [ "$(uname -s)" = Linux ]; then
    private=:Z shared=,z
fi

note "reviewing $name ${base_sha:0:9}..${head_sha:0:9} with $LLM_MODEL; results in $out"
status=0
podman run --rm --init --cap-drop=all --security-opt=no-new-privileges \
    --timeout 7200 \
    --env LLM_PROVIDER --env LLM_BASE_URL --env LLM_MODEL --env LLM_API_KEY \
    --volume "$copy:/src$private" \
    --volume "$out:/out$private" \
    --volume "$config:/config/agent:ro$shared" \
    "$image" \
    tarvik ask --trace --config-dir /config/agent --workspace /src \
    --llm-max-tokens 32768 --llm-timeout 600 \
    "$(cat "$out/prompt.md")" \
    > "$out/review.md" 2> "$out/trace.log" || status=$?

# The agent or a program that it ran may have printed the key.
perl -pi -e 's/\Q$ENV{LLM_API_KEY}\E/[key]/g' "$out"/*.md "$out/trace.log"

if [ "$status" -ne 0 ] || ! grep -q '[^[:space:]]' "$out/review.md"; then
    note "review incomplete (exit code $status):"
    tail -n 3 "$out/trace.log" >&2
    if [ -s "$out/findings.md" ]; then
        note "findings so far: $out/findings.md"
    fi
    exit 1
fi
printf '%s\n' "$out/review.md"
