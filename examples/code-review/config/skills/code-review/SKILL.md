---
name: code-review
description: Review one change of a project, reproduce the problems, and report them with evidence
---

# Code review

Find problems that this change adds, and prove them by running the code.

## 1. Learn the rules

- Read the notes from the caller, if there are any.
- Read the project's own rules: `SPEC.md`, `CLAUDE.md`, `AGENTS.md`,
  `README.md`, `CONTRIBUTING.md`, those that exist.
- A decision that is written there is not a problem. Code that does something
  other than a written rule says is a problem.

## 2. Read the change

- Read the diff file by file: `git diff BASE...HEAD -- FILE`. Output is cut
  after 60000 characters.
- Read the code around each change, and the callers of changed functions.
- Write down for yourself what could go wrong in each changed function.

## 3. Try to break it

Build the project and run its tests first. Then test your suspicions with
small programs, scripts, fake servers or new tests. Try:

- empty, missing, very long, deeply nested and broken input;
- special characters, and other ways to write the same thing;
- each limit exactly, and one step past it;
- failures of files, networks and servers, also in the middle of an answer;
- links, paths and permissions, where the code handles files;
- secrets in errors and logs, in each form in which they can appear;
- the same thing twice, in another order, or at the same time.

For each new test in the change, ask: would it fail without the change? A
check that can never fail, or that does not check what its name says, is a
problem too. For documents and examples, follow the instructions literally and
see if they work.

A command stops after 600 seconds. Start servers in the background, send their
output to a file, and stop them afterwards.

## 4. Save each finding at once

Append each confirmed problem to `/out/findings.md` before you go on. You have
at most 150 steps, and an answer that you never give is lost.

A finding needs all of these:

- file and line;
- the input or state that causes the problem;
- what happens, and what should happen, with the rule if there is one;
- `REPRODUCED` with the command and its output, or `READ ONLY` if you did not
  run it;
- a severity: **Critical** (data loss, security hole, does not work at all),
  **Important** (wrong result or crash in a realistic case), **Minor** (rare
  case, weak test, wrong document).

Look at each finding again before you report it, and try to show that it is
wrong. Drop it if you succeed.

## 5. Do not report

- style, names, formatting, or ideas for new features;
- problems that exist without this change;
- "could" and "might" without an input that shows the problem.

## 6. Final answer

Give the whole review in Markdown, not only a reference to the file:

- `## Findings`: numbered, most severe first. "No findings" is a good answer.
- `## Checked and correct`: what you tested, and how.
- `## Not checked`: what you left out, and why.
