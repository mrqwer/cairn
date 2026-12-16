---
name: review
description: Review the current diff for bugs before a commit
---

Read `git diff` (and `git diff --cached`). For each change, look for wrong logic, missing error
handling, missed edge cases and tests that do not test the change. Report findings ordered by
severity with file and line; say "no findings" when there are none. Do not edit files.
