# ReviewRabbit website

The marketing site and documentation build to static HTML with Jekyll. Run these commands from `website/` with Ruby 4.0 and Bundler 4.1.0. The build copies the same rabbit mark used by the application.

```sh
BUNDLE_FROZEN=true bundle install
sh build
bundle exec ruby -run -e httpd dist --bind-address=127.0.0.1 --port=8080
```

Open <http://127.0.0.1:8080>. Run `sh build` again after changes to preview the same output that deploys.

Feature pages live in `_features/`, with captures in `assets/media/`. Instructions and configuration guides live in `_guides/`.

## Deploy

From `website/`, build and deploy the static assets to Cloudflare.

```sh
sh build
npx --yes wrangler@4.176.0 deploy
```
