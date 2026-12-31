---
name: review-summary
description: Join the reviews of several areas into one, after checking the evidence of each finding
---

# Join the reviews

Other agents reviewed one area each. Their reviews are in `/out/areas/`. Read all
of them.

## 1. Check each finding

- Repeat its proof in `/src`: build the project and run the command, or write
  the small test again.
- Compare it with the project's rules, for example `SPEC.md`, and with the notes
  from the caller. Read the rule yourself.
- Try to show that it is wrong.

Keep a finding if the proof works and a rule or common sense calls the result
wrong. A comment or a test that calls it intended is no reason to drop it: say
in the finding that they contradict the rule. Drop a finding only with a reason.

Do not start a new review. If you see another problem by chance, add it.

## 2. Join them

- Put findings with the same cause together.
- Set the severity again, for all findings by the same measure: **Critical**
  (data loss, security hole, does not work at all), **Important** (wrong result
  or crash in a realistic case), **Minor** (rare case, weak test, wrong
  document).
- Leave out style, ideas for new features, and problems that exist without this
  change.

## 3. Final answer

Give the whole review in Markdown:

- `## Findings`: numbered, most severe first. Each with file and line, the input
  or state, what happens, what should happen, and `REPRODUCED` with the command
  and its output, or `READ ONLY`. "No findings" is a good answer.
- `## Dropped`: each finding that you dropped, with the reason in one line.
- `## Checked and correct`: a short list for each area.
- `## Not checked`: also areas whose review is incomplete.
