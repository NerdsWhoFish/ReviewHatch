---
title: Code navigation
description: Follow code from a diff into the revision you're reviewing.
intro: Inspect a symbol, look up its definition or references, and read unchanged code without losing your place in the change.
caption: The file outline and a type lookup use the exact proposed revision.
---

## Navigate either side of a diff

With a matching language server configured, select a symbol in the old or new source. Available actions include definitions, type definitions, implementations, and references. A lookup can open an unchanged file from the capture. Pin that preview if you need to compare two places.

## See the proposed result

The outline lists symbols and jumps to their lines. When the language server offers a rename or fix, preview its edits in the Inbox. Previewing leaves the worktree untouched.

[Configure a language server](/docs/configuration/#linters-and-language-servers)
