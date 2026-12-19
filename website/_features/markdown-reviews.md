---
title: Markdown reviews
description: Give line-by-line feedback on a plan before work starts.
intro: An agent can submit a Markdown document to the Inbox for asynchronous review, including plans, design notes, and draft documentation.
caption: A submitted Markdown plan available for comments.
---

## Submit a document

Run this from the originating agent session in a trusted workspace.

```sh
reviewrabbit agent submit <<'JSON'
{"requestId":"plan-1","kind":"markdown","title":"Proposed plan","markdown":"# Plan\nCheck the boundary first."}
JSON
```

Open the document in the Inbox, annotate a line or a range, and send feedback. ReviewRabbit keeps the comments with the submitted revision and sends them back to the originating session.
