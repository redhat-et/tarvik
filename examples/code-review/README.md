# Code review agent

Reviews the changes of a branch with Tarvik and any OpenAI-compatible model,
and writes the review to a Markdown file. The agent can build and run the
project, so it can prove the problems that it reports.

**This is an experiment.** It shows how to build a larger job from several small
agents. It misses problems and is slow, see [How good is it?](#how-good-is-it).
Use it as a second opinion, not as your only review.

## Set up

Build the image from the root of the repository. It has Tarvik, Git, and tools
for Go and Rust projects:

```bash
make image-reviewer
```

Put the settings of the model into a file outside of any repository, for example
`~/.config/llm.env`:

```bash
LLM_BASE_URL=https://models.example.com/v1
LLM_MODEL=my-model
LLM_API_KEY=my-key
```

If the model server runs on your own machine, use the host name
`host.containers.internal`: in the container, `localhost` is the container.

## Review a branch

```bash
examples/code-review/review.sh --repo ~/work/my-project \
  --base main --env-file ~/.config/llm.env --task notes.md
```

The script prints the path of the finished review. All messages go to stderr.

| Option | Meaning | Default |
| ------ | ------- | ------- |
| `--repo` | Repository | Current directory |
| `--base` | Branch or commit to compare with | `main` |
| `--head` | Branch or commit to review | `HEAD` |
| `--task` | File with notes for the reviewer | None |
| `--model` | Model | `LLM_MODEL` |
| `--config` | Tarvik config directory | [`config/`](config/) |
| `--image` | Container image, for projects that need other tools | `localhost/tarvik-reviewer:latest` |
| `--env-file` | Shell file with the model's settings | The environment |
| `--out` | Directory for the results, new or empty | A new one in `~/.local/state/tarvik-review/` |
| `--deep` | Review in three steps, see below | One agent |

Use the notes to name files or problems to look at, and decisions that the
reviewer should accept.

| Result | Content |
| ------ | ------- |
| `review.md` | The review |
| `findings.md` | Findings, written while the agent works |
| `trace.log` | Steps, tokens and errors |
| `prompt.md` | The task that the agent got |

## Review in three steps

A single agent often stops after its first good finding. With `--deep`, the
script starts several agents, each in its own container:

1. **Plan:** one agent reads the change, writes down what could be wrong, and
   splits the work into two to five areas.
1. **Areas:** one agent for each area tries out these suspicions and looks for
   other problems. These agents work at the same time and know only their own
   task.
1. **Summary:** one agent repeats the proof of each finding, removes doubles,
   and lists what it dropped and why.

The results of the steps are in the folders `plan/`, `area-1/` and so on, and
`summary/`; only `review.md` and `findings.md` are at the top. If the planner or
an area fails, `review.md` starts with a list of what is missing, and the exit
code is 1. If the summary fails, there is no `review.md`: read the reviews in
`summary/areas/`.

## How good is it?

We tried it with GLM-5.3 on three finished changes of a small Rust project with
tests in Go. Earlier reviews had found 12 problems in them.

| | One agent | Three steps |
| --- | --- | --- |
| Known problems found, all three changes together | 0 or 1 of 12 | 7 of 12 |
| Reviews that failed | 0 of 12 | 2 of 8 |
| Time for one review | 19 to 42 minutes | 49 to 94 minutes |

The number of problems counts only finished reviews. One review failed because
the planner lost its way, which is fixed now. The other one got an empty answer
from the model server, which can still happen: start it again.

The reviews in three steps also found new problems, mostly rules without a
good test. We found no clearly false claim among them, but we didn't repeat
every proof, and about one in five was a matter of opinion. Two reviews of the same change find different problems.

## Exit codes

The exit code is 0 for a finished review, 1 if the review failed or is
incomplete, and 2 for wrong options or settings. After an incomplete review,
look at `findings.md`, or with `--deep` at `area-1/findings.md` and so on.

## Use it from a coding agent

1. Commit the changes. The script doesn't review uncommitted ones.
1. Write the notes, and run the script in the background. To stop it, use
   `kill PID`: programs in the background often ignore Ctrl-C and `kill -INT`.
1. Read the file at the printed path.
1. Check each finding against the code before you change anything. Reviewers
   can be wrong.

## Limits

- **Review only branches that you trust.** The agent runs the project's code in
  a container without access to your repository. But that code can use the
  network and read the model's key.
- The project's code and its command output go to the model server.
- Files in Git LFS and submodules are not in the copy, only their pointers.
- After `kill -9`, the script can't clean up. Its containers go on for up to
  two hours: look for `tarvik-review` in `podman ps`.
- An agent stops after 250 steps or two hours.
