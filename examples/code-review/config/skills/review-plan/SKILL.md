---
name: review-plan
description: Prepare a review of one change, by finding suspicions and splitting them into areas for other reviewers
---

# Plan a review

Other agents will do the review, one for each area, at the same time. They know
nothing that you do not write down: they do not see your work, and not each
other's. Your job is to find out where this change is probably wrong.

## 1. Learn the rules

Read the notes from the caller, and the project's own rules: `SPEC.md`,
`CLAUDE.md`, `AGENTS.md`, `README.md`, those that exist. Comments, tests and
notes about the work are not rules.

## 2. Read everything

Read the whole change, file by file, with the code around it, and its tests.
Find out how to build the project, run it and run its tests, and try it once.

You need about 30 steps, mostly for reading. After 40 steps, write the areas
with what you know. In particular:

- Do not test your suspicions: that is the job of the others.
- Install nothing. If a tool is missing, for example Podman, write that into
  the area and go on.
- Do not study other projects, images or packages on the network. A question
  about them is a suspicion for the area.

## 3. Find suspicions

Take each rule that the change touches, sentence by sentence, and look for the
code that does it. Then take each changed function and ask:

- Is there an input or state for which code and rule differ, even a little?
- What do two rules or two paths do together? What does the code do with
  something that it kept from an earlier step?
- Does a test or a comment call something intended that a rule forbids?
- For each check, filter, parser and limit: in which **other forms** can the
  same input come? Look at the rules of the format.
- What happens if a step fails in the middle, or while another failure is
  handled?
- Which test would still pass if the code that it covers were broken?
- Which instructions in documents or examples do not work or are not safe, if
  somebody follows them literally?

A suspicion is concrete: an input, what the rule expects, and what you think the
code does. You do not have to prove it. Do not drop it because it looks
unlikely, or because somebody seems to have wanted it that way.

## 4. Write the areas

Split the change into two to five areas that can be reviewed alone. Areas that
the caller names come first. Together they must cover the whole change, also
its tests and documents.

Write one file for each area: `/out/area-1.md`, `/out/area-2.md`, and so on. Each
file must be complete on its own:

- the files of the area, and what they do;
- the commands to build and run the project and its tests, which you tried;
- what a reviewer needs to try things out, for example a working settings file
  and the format of a fake server's answer;
- the rules for this area, word for word;
- 5 to 12 numbered suspicions, the most likely and most dangerous first. For
  each: exact input, expected result by the rule, suspected result;
- decisions that are already made and are not findings.

End each file with: "Confirm or refute each suspicion by running the code, and
give the evidence for each. Then look for problems that are not in this list."

## 5. Answer

Give a short list of the areas, each with its main suspicion.
