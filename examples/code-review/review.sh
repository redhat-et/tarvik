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
  --deep           plan the review, then use a separate agent for each area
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
deep=

while [ $# -gt 0 ]; do
    case $1 in
        -h|--help) usage; exit 0 ;;
        --deep) deep=1; shift ;;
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

# Each agent works in its own copy, which has only the history up to the head
# commit.
work=$(mktemp -d "${TMPDIR:-/tmp}/tarvik-review.XXXXXX")
work=$(cd "$work" && pwd -P)
jobs=
cleanup() {
    trap - EXIT
    # shellcheck disable=SC2086 # a list of process IDs
    [ -z "$jobs" ] || { kill $jobs 2>/dev/null; wait; } || true
    chmod -R u+w "$work" 2>/dev/null || true
    rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# SELinux labels. Several agents share the config directory.
private='' shared=''
if [ "$(uname -s)" = Linux ]; then
    private=:Z shared=,z
fi

facts() {
    printf 'Review one change of the project "%s". The project is in /src.\n\n' "$name"
    printf 'Base: %s\nHead: %s (checked out)\n\n' "$base_sha" "$head_sha"
    # shellcheck disable=SC2016 # the backquotes are Markdown
    printf 'Show the change with `git diff %s...%s`. Changed files:\n\n' "$base_sha" "$head_sha"
    git -C "$repo" diff --stat=200 "$base_sha" "$head_sha"
    if [ -n "$task" ]; then
        printf '\n## Notes from the caller\n\n'
        cat "$task"
    fi
}

# run_agent DIR runs one agent with the task in DIR/prompt.md. DIR is /out in
# the container. It fails if the agent fails or gives no answer.
run_agent() {
    local dir=$1 copy status=0 child
    copy=$(mktemp -d "$work/copy.XXXXXX")
    git -C "$copy" init -q
    git -C "$copy" fetch -q "$repo" "$head_sha"
    git -C "$copy" -c advice.detachedHead=false checkout -q "$head_sha"
    : > "$dir/findings.md"

    # The task is not on the command line: agents stop their test programs by
    # name, and a file name in the task could match the agent itself.
    podman run --rm --init --cap-drop=all --security-opt=no-new-privileges \
        --timeout 7200 \
        --env LLM_PROVIDER --env LLM_BASE_URL --env LLM_MODEL --env LLM_API_KEY \
        --volume "$copy:/src$private" \
        --volume "$dir:/out$private" \
        --volume "$config:/config/agent:ro$shared" \
        "$image" \
        tarvik ask --trace --config-dir /config/agent --workspace /src \
        --llm-max-tokens 32768 --llm-timeout 600 \
        "Your task is in the file /out/prompt.md. Read it with: cat /out/prompt.md" \
        > "$dir/review.md" 2> "$dir/trace.log" &
    child=$!
    trap 'kill "$child" 2>/dev/null' TERM
    wait "$child" || status=$?
    trap - TERM

    # The script reads these files outside of the container, so it must not
    # follow links that the agent made.
    find "$dir" -type l -delete
    # The agent or a program that it ran may have printed the key.
    find "$dir" -type f -exec perl -pi -e 's/\Q$ENV{LLM_API_KEY}\E/[key]/g' {} +
    [ "$status" -eq 0 ] && grep -q '[^[:space:]]' "$dir/review.md"
}

# start DIR runs an agent in the background and sets job to its process ID.
start() {
    run_agent "$1" &
    job=$!
    jobs="$jobs $job"
}

failed() {
    note "$1:"
    tail -n 3 "$2/trace.log" >&2 || true
    if [ -s "$2/findings.md" ]; then
        note "findings so far: $2/findings.md"
    fi
}

note "reviewing $name ${base_sha:0:9}..${head_sha:0:9} with $LLM_MODEL; results in $out"

if [ -z "$deep" ]; then
    facts > "$out/prompt.md"
    start "$out"
    if ! wait "$job"; then
        failed "review incomplete" "$out"
        exit 1
    fi
    printf '%s\n' "$out/review.md"
    exit
fi

# Step 1: one agent reads the change and writes a task for each area.
mkdir -p "$out/plan"
{
    printf 'Step: plan. Load the skill "review-plan" and follow it.\n\n'
    facts
} > "$out/plan/prompt.md"
start "$out/plan"
incomplete=
if ! wait "$job"; then
    # It may have run out of rounds after it wrote some areas.
    failed "the plan is incomplete" "$out/plan"
    incomplete=1
fi

# Step 2: one agent for each area, all at the same time.
areas=
pids=
for n in 1 2 3 4 5; do
    [ -s "$out/plan/area-$n.md" ] || continue
    mkdir -p "$out/area-$n"
    {
        printf 'Step: area %s of a larger review. Load the skill "code-review" and follow it.\n' "$n"
        printf 'Other reviewers work on the other areas. Review only the area below.\n\n'
        facts
        printf '\n## Your area\n\n'
        cat "$out/plan/area-$n.md"
    } > "$out/area-$n/prompt.md"
    start "$out/area-$n"
    areas="$areas $n"
    pids="$pids $job"
done
if [ -z "$areas" ]; then
    note "review incomplete: the plan has no areas, see $out/plan/review.md"
    exit 1
fi
for file in "$out/plan"/area-*.md; do
    case $file in
        */area-[1-5].md) ;;
        *) note "the plan has more than 5 areas; not reviewed: $file" ;;
    esac
done
note "reviewing areas:$areas"

# Step 3: one agent checks and joins the results.
mkdir -p "$out/summary/areas"
# shellcheck disable=SC2086 # a list of process IDs, in the order of the areas
set -- $pids
for n in $areas; do
    result=$out/summary/areas/area-$n.md
    if wait "$1"; then
        cat "$out/area-$n/review.md" > "$result"
    else
        failed "area $n is incomplete" "$out/area-$n"
        incomplete=1
        {
            printf 'This review is incomplete: the agent stopped before its answer. Findings so far:\n\n'
            cat "$out/area-$n/findings.md"
        } > "$result"
    fi
    {
        printf '# Area %s\n\n' "$n"
        cat "$out/area-$n/findings.md"
        printf '\n'
    } >> "$work/findings.md"
    shift
done
cp "$work/findings.md" "$out/findings.md"
{
    printf 'Step: summary. Load the skill "review-summary" and follow it.\n\n'
    facts
} > "$out/summary/prompt.md"
start "$out/summary"
if ! wait "$job"; then
    failed "review incomplete, the summary failed" "$out/summary"
    note "reviews of the areas: $out/summary/areas"
    exit 1
fi
cp "$out/summary/review.md" "$out/review.md"
if [ -n "$incomplete" ]; then
    note "review incomplete, see the messages above: $out/review.md"
    exit 1
fi
printf '%s\n' "$out/review.md"
