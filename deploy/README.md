# Dewaloker production

GitHub Actions publishes an image to GHCR after CI passes on `main`. Each repo deploys its own image by digest. Docker Compose checks the new container's health and restores the previous image if the check fails. Caddy serves the frontend and Go API over HTTPS at `asah.boysteven.com`. PostgreSQL and FastAPI are available only on the Compose network.

The VPS uses `/srv/dewaloker` for the Compose file, Caddyfile, `production.env` with the database password, and `images.env` with the deployed image digests. The `dewaloker-deploy` SSH account uses a separate forced-command key per repo. Each key invokes the root-owned `/usr/local/sbin/dewaloker-release` for its service. The registry token comes from the workflow and is used only for that pull.

Each repo uses the `PRODUCTION_SSH_KEY` Actions secret and `PRODUCTION_SSH_HOST` and `PRODUCTION_KNOWN_HOSTS` Actions variables. A manual run of its CI workflow on `main` also publishes and deploys. Changes to the server's Compose or Caddy configuration are applied on the VPS.

Before rolling out the admin workspace, install the updated Compose file under
`/srv/dewaloker` and put `ADMIN_USERNAME` and `ADMIN_PASSWORD_HASH` in
`production.env`. Quote the bcrypt hash with single quotes. Release the AI
service first, then the API, then the frontend. The API creates the draft and
session tables when it starts.

To inspect the deployed stack on the VPS:

```sh
cd /srv/dewaloker
sudo docker compose --env-file production.env --env-file images.env ps
curl --fail https://asah.boysteven.com/api/v1/status
```
