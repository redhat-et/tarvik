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
  --out DIR        directory for the results, new or empty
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
# A Git hook sets GIT_DIR. All Git commands below would use that repository,
# also those for the copy.
# shellcheck disable=SC2046 # a list of names
unset $(git rev-parse --local-env-vars)

[ -d "$config" ] || bad "config directory not found: $config"
[ -r "$config/system-prompt.txt" ] || bad "no system-prompt.txt in the config directory: $config"
config=$(cd "$config" && pwd -P)
[ -z "$task" ] || { [ -f "$task" ] && [ -r "$task" ]; } || bad "cannot read the task file: $task"
if [ -n "$env_file" ]; then
    [ -r "$env_file" ] && [ ! -d "$env_file" ] || bad "cannot read the env file: $env_file"
    case $env_file in */*) ;; *) env_file=./$env_file ;; esac
    # A command in the file may fail. The checks below decide.
    trap 'trap - EXIT; bad "the env file ends the script: $env_file"' EXIT
    set -a +eu
    # shellcheck source=/dev/null
    . "$env_file"
    set +a -eu
    trap - EXIT
fi
[ -z "$model" ] || LLM_MODEL=$model
[ -n "${LLM_MODEL:-}" ] || bad "LLM_MODEL is not set"
[ -n "${LLM_API_KEY:-}" ] || bad "LLM_API_KEY is not set"
export LLM_MODEL LLM_API_KEY LLM_BASE_URL="${LLM_BASE_URL:-}" LLM_PROVIDER="${LLM_PROVIDER:-openai}"
# Without a URL, Tarvik would send the key to OpenAI.
[ "$LLM_PROVIDER" != openai ] || [ -n "$LLM_BASE_URL" ] || bad "LLM_BASE_URL is not set"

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
if [ -z "$out" ]; then
    state=${XDG_STATE_HOME:-${HOME:+$HOME/.local/state}}
    [ -n "$state" ] || bad "HOME is not set, use --out"
    out=$state/tarvik-review/$name-${head_sha:0:9}-$(date +%Y%m%d-%H%M%S)-$$
fi
mkdir -p "$out" 2>/dev/null || bad "cannot create the results directory: $out"
out=$(cd "$out" && pwd -P)
# The script changes and deletes files in it, and would use old areas.
[ -z "$(ls -A "$out")" ] || bad "the results directory is not empty: $out"

# Each agent works in its own copy, which has only the history up to the head
# commit.
work=$(mktemp -d "${TMPDIR:-/tmp}/tarvik-review.XXXXXX") || bad "cannot create a directory in ${TMPDIR:-/tmp}"
work=$(cd "$work" && pwd -P)
jobs=' ' # running agents: process IDs, with a space before and after each
cleanup() {
    trap - EXIT
    trap '' INT TERM HUP
    # shellcheck disable=SC2086 # a list of process IDs
    [ "$jobs" = ' ' ] || { kill $jobs 2>/dev/null; wait; } || true
    chmod -R u+rwX "$work" 2>/dev/null || true
    rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

# A copy, because the SELinux labels below stay on the files.
cp -R "$config" "$work/config"
config=$work/config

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
    git -C "$repo" diff --no-color --stat=200 --stat-count=300 "$base_sha" "$head_sha"
    if [ -n "$task" ]; then
        printf '\n## Notes from the caller\n\n'
        cat "$task"
    fi
}

# clean_results DIR makes the files of an agent safe to read and to keep.
clean_results() {
    chmod -R u+rwX "$1" 2>/dev/null || true
    # The script reads these files outside of the container, so it must not
    # follow links that the agent made. Reading a pipe would never end.
    find "$1" ! -type d ! -type f -delete
    # The agent or a program that it ran may have printed the key.
    # shellcheck disable=SC2016 # Perl variables
    find "$1" -type f -exec perl -e '
        for my $name (@ARGV) {
            open(my $in, "<", $name) or die "$name: $!\n";
            my $text = do { local $/; <$in> };
            next unless defined $text && $text =~ s/\Q$ENV{LLM_API_KEY}\E/[key]/g;
            open(my $out, ">", $name) or die "$name: $!\n";
            print $out $text or die "$name: $!\n";
            close($out) or die "$name: $!\n";
        }' {} +
}

# run_agent DIR runs one agent with the task in DIR/prompt.md. DIR is /out in
# the container. It fails if the agent fails or gives no answer. It ends only
# after the container, also after a signal: until then the agent can write.
run_agent() {
    local dir=$1 copy container status child='' stopping=''
    stop() {
        stopping=1
        [ -z "$child" ] || kill "$child" 2>/dev/null || true
    }
    trap stop TERM HUP

    copy=$(mktemp -d "$work/copy.XXXXXX")
    container=$(basename "$work")-${copy##*.}
    git -C "$copy" init -q --template=
    git -C "$copy" fetch -q "$repo" "$head_sha"
    # Without the user's settings: filters, line ends and hooks would change
    # the files.
    GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 \
        git -C "$copy" -c advice.detachedHead=false checkout -q "$head_sha"
    : > "$dir/findings.md"
    : > "$dir/trace.log"

    # The task is not on the command line: agents stop their test programs by
    # name, and a file name in the task could match the agent itself.
    # The answer goes to a file that the agent cannot change.
    podman run --rm --init --cap-drop=all --security-opt=no-new-privileges \
        --name "$container" --timeout 7200 \
        --env LLM_PROVIDER --env LLM_BASE_URL --env LLM_MODEL --env LLM_API_KEY \
        --volume "$copy:/src$private" \
        --volume "$dir:/out$private" \
        --volume "$config:/config/agent:ro$shared" \
        "$image" \
        tarvik ask --trace --config-dir /config/agent --workspace /src \
        --llm-max-tokens 32768 --llm-timeout 600 \
        "Your task is in the file /out/prompt.md. Read it with: cat /out/prompt.md" \
        > "$copy.answer" 2>> "$dir/trace.log" &
    child=$!
    [ -z "$stopping" ] || stop
    # A signal ends "wait", but not the container.
    while :; do
        status=0
        wait "$child" || status=$?
        if [ -z "$stopping" ] || ! kill -0 "$child" 2>/dev/null; then
            break
        fi
    done
    # If the podman command died, its container is still running.
    if [ "$status" -ne 0 ] && ! podman rm --force --ignore "$container" >/dev/null 2>&1; then
        note "cannot remove the container. It may still run and write the key into $dir."
        note "Stop it with: podman rm --force $container"
    fi

    clean_results "$dir"
    [ -f "$dir/findings.md" ] || { rm -rf "$dir/findings.md"; : > "$dir/findings.md"; }
    grep -q '[^[:space:]]' "$copy.answer" || return 1
    rm -rf "$dir/review.md"
    mv "$copy.answer" "$dir/review.md"
    clean_results "$dir"
    [ "$status" -eq 0 ]
}

# start DIR runs an agent in the background and sets job to its process ID.
start() {
    run_agent "$1" &
    job=$!
    jobs="$jobs$job "
}

# finish JOB waits for an agent and returns its result.
finish() {
    local status=0
    wait "$1" || status=$?
    # The system can give this ID to another program now.
    jobs=${jobs/ $1 / }
    return "$status"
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
    if ! finish "$job"; then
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
gaps= # what the review does not cover, as a Markdown list
gap() {
    note "$1"
    gaps="$gaps- $1"$'\n'
}
if ! finish "$job"; then
    # It may have run out of rounds after it wrote some areas.
    failed "the planner stopped early" "$out/plan"
    gap "the plan is incomplete, so parts of the change may be missing"
fi

# Step 2: one agent for each area, all at the same time.
areas=
pids=
for n in 1 2 3 4 5; do
    [ -f "$out/plan/area-$n.md" ] && [ -s "$out/plan/area-$n.md" ] || continue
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
for file in "$out/plan"/area*; do
    [ -e "$file" ] || continue
    n=${file##*/area-}
    n=${n%.md}
    case "$areas " in
        *" $n "*) [ "$file" != "$out/plan/area-$n.md" ] || continue ;;
    esac
    gap "not reviewed: plan/${file##*/} (only area-1.md to area-5.md count, and not if empty)"
done
note "reviewing areas:$areas"

# Step 3: one agent checks and joins the results.
mkdir -p "$out/summary/areas"
# shellcheck disable=SC2086 # a list of process IDs, in the order of the areas
set -- $pids
for n in $areas; do
    result=$out/summary/areas/area-$n.md
    if finish "$1"; then
        cat "$out/area-$n/review.md" > "$result"
    else
        failed "area $n is incomplete" "$out/area-$n"
        gap "the review of area $n stopped early"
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
    if [ -n "$gaps" ]; then
        printf '\n## Gaps in this review\n\nList them under "Not checked":\n\n%s' "$gaps"
    fi
} > "$out/summary/prompt.md"
start "$out/summary"
if ! finish "$job"; then
    failed "review incomplete, the summary failed" "$out/summary"
    note "reviews of the areas: $out/summary/areas"
    exit 1
fi
{
    [ -z "$gaps" ] || printf '**This review is incomplete:**\n\n%s\n' "$gaps"
    cat "$out/summary/review.md"
} > "$out/review.md"
if [ -n "$gaps" ]; then
    note "review incomplete, see the messages above: $out/review.md"
    exit 1
fi
printf '%s\n' "$out/review.md"
