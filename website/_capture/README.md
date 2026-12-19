# Capture the product UI

Run these commands from the repository root:

```sh
mise exec -- npm ci --prefix web
mise exec -- npm run build --prefix web
mise exec -- node website/_capture/serve.mjs web/dist
```

Follow the loopback URL it prints.
The server renders the application bundle with synthetic review records.
It uses fixture data for agents, reviewers, language-server responses, and GitHub.

Add `?scenario=edit-queue#session=sparrow` for an explicit queue, or `#session=sparrow&review=retry` to open the example diff.
`data.mjs` lists the other scenario and review names.
Open session controls and source navigation in the browser as usual.
Save screenshots as WebP under `website/assets/media/`.
