# Deploying Family Budget on a Synology NAS (or any Docker system)

The app runs as two containers from images on GitHub Container Registry (GHCR):

- **backend** (`ghcr.io/frankandreas/family-budget-dashboard/backend`): the API, with the SQLite
  database in `./data`
- **frontend** (`ghcr.io/frankandreas/family-budget-dashboard/frontend`): nginx serving the app on
  port 8080 inside the container, forwarding `/api` to the backend

Same setup as the family-chore app (SQLite variant), so both run side by side on one NAS.

## Prerequisites
- A Synology NAS with **Container Manager** (Docker) installed.
- SSH access to the NAS (**Control Panel → Terminal & SNMP → Enable SSH**).
- If the GitHub repository or its packages are **private**, a GitHub token with `read:packages`
  (see [Automatic Updates](#automatic-updates)).

## Installation

1. **Choose the user the app runs as** (recommended). The backend container runs as a DSM user, so
   the app's files belong to a real, unprivileged account. Reuse the user you created for family-chore,
   or create one in **Control Panel → User & Group → Create** (e.g. `familyapps`), with a random password
   and no application permissions. On the shared folder that holds the app folder (e.g. `docker`), give
   it **Read only** (or no access): the nightly update runs as root, so the app's user must not be able
   to change `compose.yaml` or `nas-update.sh`. It still writes `data/`, because it owns it. Look up
   its IDs over SSH:
   ```bash
   id familyapps    # e.g. uid=1031(familyapps) gid=100(users)
   ```
   Skip this step to run as the image's built-in user instead (999:999).
2. **Prepare the folder.** Create the app folder (e.g. `/volume1/docker/family-budget`) and upload
   `docker-compose.yml` into it **renamed to `compose.yaml`**. Then create the data folder, owned by the
   app's user:
   ```bash
   cd /volume1/docker/family-budget
   sudo mkdir -p data
   sudo chown -R 1031:100 data    # the IDs from step 1, or 999:999
   ```
3. **Create `.env`** with the user's IDs, the port and the family hub (see `.env.example` for all settings, and
   [Logging in: the family hub](#logging-in-the-family-hub)):
   ```bash
   printf 'PUID=1031\nPGID=100\nPORT=8081\nHUB_URL=http://<NAS_IP>:8086\nHUB_PUBLIC_URL=https://home.local.<domain>\n' | sudo tee .env
   sudo chmod 600 .env
   ```
   `PORT` is the port on the NAS (default 8081; family-chore uses 8080).
4. **Start** it:
   ```bash
   sudo docker-compose pull
   sudo docker-compose up -d
   ```
   Or in Container Manager: **Project → Create**, choose the folder (it must contain `compose.yaml`
   and `.env`), **Next → Done**.
5. Set up [HTTPS at home](#https-at-home-recommended) and open `https://budget.local.<domain>`: the family hub's
   login only reaches the app at an address under `local.<domain>`.

### Logging in: the family hub

The app has no PINs or users of its own: the family logs in at the family hub (FrankAndreas/family-hub, its
README_DOCKER.md), which sets its login for every app at `*.local.<domain>`. Set it up first, then in the hub's
**Einstellungen → Apps**:

1. Add the app (or edit its tile): home address `https://budget.local.<domain>`, **App key** `budget` (the app's
   `HUB_APP_KEY`), and tick everyone who uses it, including younger children (they see their own costs, read-only).
2. Opening the app without a login sends you to the hub and back. The people come from the hub within a minute; in
   **Settings → Family** you set what only this app knows: Jugendlohn or not, and receipt-mail addresses.

Someone whose access is taken away (or who is deactivated) in the hub is hidden here with all their data; if they get
access again, it is all back. **Settings → Family → Removed in the family hub** deletes their data for good.

PINs, the language and logging out on every device are in the hub; **Log out** here goes to the hub, which ends the login for all
family apps and shows its login. For English as the default of a new database's categories, set `DEFAULT_LANGUAGE=en` in `.env`.

**Switching an existing installation** to the hub: add `HUB_URL`, `HUB_PUBLIC_URL`, and `HUB_APP_KEY` to
the backend's `environment:` in the NAS's `compose.yaml` (as in `docker-compose.yml`; a value only
in `.env` doesn't reach the container), set them in `.env`, then `sudo docker-compose up -d`. A person from before the
hub is linked to the hub person with the same name and role at the first login, and only then (rename one of them
first if they differ; tick everyone who had an account here before that first login). Someone left unlinked stays
under **Removed in the family hub**, where a parent deletes their data;
`SECRET_KEY` and `INITIAL_ADMIN_PIN` are no longer used.

`data/` holds everything worth keeping: the database `budget.db` and the stored receipts in
`data/attachments/`. Back up the whole folder: the update script's database backup does not include the receipts.

### Linking to the household inventory (optional)

With the household inventory (FrankAndreas/family-inventory) running, a booking or an investment can show the things it
became, and offer to add one. Two settings, in `.env` and in the backend's `environment:` (as in `docker-compose.yml`):

- `INVENTORY_URL`: how this backend reaches the inventory, e.g. `http://<NAS_IP>:8089` (it is asked with the person's
  own family login, from the backend, at home only).
- `INVENTORY_PUBLIC_URL`: the browser's address of the inventory, e.g. `https://inventar.local.<domain>`, for the
  links.

Either one empty means no connection and no button. If the inventory is down, the booking still works; the button
just offers to add a thing.

### HTTPS at home (recommended)

The family hub's login only reaches the app at `https://budget.local.<domain>` (its cookie is for `local.<domain>`
and needs HTTPS), and on plain HTTP it would cross the Wi-Fi unencrypted, where any device on the network (guest
Wi-Fi, a smart-home gadget) could read it. The NAS's own reverse proxy fixes this
with a free Let's Encrypt certificate. You need a domain whose DNS is at Cloudflare (the one the receipt mails use is
fine). Nothing is opened to the internet: the names point to the NAS's home address, and the router forwards no port.

The example names are `budget.local.<domain>` for the app and `nas.local.<domain>` for DSM. One wildcard
certificate for `*.local.<domain>` covers all of them.

1. **DNS record.** In the Cloudflare dashboard: your domain → **DNS → Records → Add record**: type `A`, name
   `*.local` (with the star), IPv4 address `<NAS_IP>`, proxy status **DNS only** (grey cloud). Records you already
   have, such as the tunnel's, keep working: a name of its own wins over the wildcard. Check from a home device:
   ```bash
   nslookup budget.local.<domain>    # must answer <NAS_IP>
   ```
   If it answers but the browser can't connect, or it answers nothing although the record is there, the router
   blocks DNS answers with home addresses. Then use the **DNS Server** package on the NAS instead.
2. **Certificate.** DSM's built-in Let's Encrypt can't issue a wildcard certificate for your own domain, so use
   [acme.sh](https://github.com/acmesh-official/acme.sh) on the NAS with a Cloudflare API token that may edit that
   zone's DNS (acme.sh adds a short-lived `_acme-challenge` record and removes it again). Keep the token in
   acme.sh's config, never in this folder. As root (`sudo -i`; acme.sh refuses `sudo <command>`), with acme.sh in
   `~/.acme.sh` of your DSM user:
   ```bash
   ACME=/var/services/homes/<user>/.acme.sh
   $ACME/acme.sh --issue --dns dns_cf -d '<domain>' -d '*.local.<domain>' --ecc --home $ACME
   # Copy it into DSM; acme.sh remembers this, so every renewal updates DSM too
   env SYNO_USE_TEMP_ADMIN=1 SYNO_CERTIFICATE="<domain>" $ACME/acme.sh --deploy -d '<domain>' --ecc \
     --deploy-hook synology_dsm --home $ACME
   ```
   `SYNO_CERTIFICATE` is the description of the certificate in **Control Panel → Security → Certificate**; a new
   one is created if none has it. For renewals, add a daily task in **Control Panel → Task Scheduler → Create →
   Scheduled Task → User-defined script**, user `root`:
   `/var/services/homes/<user>/.acme.sh/acme.sh --cron --home /var/services/homes/<user>/.acme.sh`.
   Certificates last 90 days and are renewed after 60, so a failed renewal leaves a month to notice it.
3. **Reverse proxy.** **Control Panel → Login Portal → Advanced → Reverse Proxy → Create**:

   | | Source | Destination |
   |---|---|---|
   | App | HTTPS, `budget.local.<domain>`, port 443, **Enable HSTS** | HTTP, `localhost`, port 8081 |
   | DSM (optional) | HTTPS, `nas.local.<domain>`, port 443, **Enable HSTS** | **HTTPS**, `localhost`, port 5001 |

   For DSM also add **Custom Header → Create → WebSocket**. HSTS makes a browser use HTTPS on its own after the
   first visit.
4. **Assign the certificate.** **Control Panel → Security → Certificate → Settings**: pick the `*.local.<domain>`
   certificate for both reverse proxy entries.
5. **Open** `https://budget.local.<domain>` on each phone (type `https://` the first time) and save it to the home
   screen, or open it from the family hub's start page.

Port 8081 stays open on plain HTTP: the Cloudflare tunnel for [receipt mails](#receipt-mails-cloudflare-email-worker-optional)
reaches the app there. That last step stays inside the NAS when the tunnel runs on it; the logins never take it.

### Reading receipts with the Infomaniak AI (optional)

A receipt (photo, PDF, or an e-mail saved as `.eml`) becomes one booking with its items; the AI reads it and you
check everything before it is booked. Only the file and the names of your expense categories and tags are sent.

What the AI service sees (Infomaniak processes it in Switzerland and says it doesn't use it for training):

- **Photos:** the whole picture (without the phone's location data), so everything printed on the receipt, including
  what was bought. Pharmacy or doctor bills reveal health information: scan those with **Read with AI** off.
- **PDFs and mails:** their text without e-mail addresses, phone numbers and the From/To lines of a forwarded mail;
  names and street addresses in the text still go.
- **Bank statements** (category suggestions): only the booking texts no rule knows, without IBANs, card numbers or
  amounts. TWINT and transfer texts between people (they carry the person's name) are never sent.

1. In the Infomaniak Manager, create an API token with **only the `ai-tools` scope** and a lifetime (e.g. one year),
   and note the AI product's ID (*Cloud Computing → AI Tools*). Set a **spending limit** on the AI product.
2. Put both in `.env` on the NAS (never in the repository):
   `INFOMANIAK_AI_TOKEN=…` and `INFOMANIAK_AI_PRODUCT_ID=…`, then `sudo docker-compose up -d`.
3. Optional: `RECEIPT_AI_MODEL` (default `google/gemma-4-31B-it`) and `RECEIPT_AI_READS_PER_HOUR` (default 30 per
   person; `0` turns reading off while keeping the token).

The NAS needs outgoing HTTPS to `api.infomaniak.com`. Without a token, receipts can still be typed in and attached.

**Settings → Data Management** exports your data as a ZIP of CSV files for analysis (pandas, Jupyter, a
local LLM; a README inside explains the columns) and imports transactions in bulk from a CSV or JSON file,
for example one written by a receipt-reading tool. The import format is described in
[`docs/import-format.md`](docs/import-format.md).

### Scanning a pile of receipts with the phone

Parents open the app on the phone (home Wi-Fi) and tap **📷 Scan receipts** in the inbox or above the bookings. The
phone's camera opens; after each photo, **📷 Next receipt** opens it again. Each photo is uploaded right away and
waits in the inbox; the AI reads it in the background (it counts toward the hourly reads of whoever took it). With
**Read with AI** off (e.g. for doctor bills), the photos are never sent to the AI and are typed in when checked.
Later, **Check next** opens the photos one after another in the order they were taken, next to the photo to check
against, and **Book & next** books one and opens the next. Photos stay in the inbox until they are booked or deleted: nothing removes them automatically.

The photos are meant to stay in the app only. After the first deploy, check once on each phone that photos taken
this way don't show up in the phone's gallery (some camera apps keep a copy).

### Receipt mails (Cloudflare Email Worker, optional)

Parents forward receipt mails (webshop orders, invoices) to e.g. `invoice@<domain>`. They wait unopened in an inbox
on the **Accounts** tab; a parent picks the account and **releases** one, then the AI reads it (if set up) and the
usual receipt form opens. Mails are taken only

- if Cloudflare found them authentic (`dmarc=pass`; the worker checks this), and
- from an address registered for a family member in **Settings → Family** (the app checks this).

Everything else is rejected, and the sender gets a bounce. The app stays home-network only: the tunnel opens just
the one path the worker posts to, behind Cloudflare Access. Unreleased mails are deleted after 30 days.

The setup is the same as family-job-tracking's "Incoming e-mails", with these names. Cloudflare renames dashboard
menus from time to time.

1. **Secret for the app.** Add it to `.env`. If your `compose.yaml` is older than this feature, also add the line
   `- INBOUND_SECRET=${INBOUND_SECRET:-}` to the backend's `environment:` (see [Updates](#updates)). Then restart:
   ```bash
   echo "INBOUND_SECRET=$(openssl rand -hex 32)" | sudo tee -a .env
   sudo docker-compose up -d
   sudo docker logs budget-backend 2>&1 | grep "Receipt mails"
   ```
   The log must say `Receipt mails: configured`; `not configured` means the container doesn't get the variable.
   Mails then bounce or go to the fallback address, and the backend answers the worker with 503.
2. **Tunnel route for the worker only.** In **Zero Trust → Networks → Connectors → Cloudflare Tunnels**, open the
   NAS's tunnel → **Published application routes** → **Add**:
   - subdomain e.g. `budget-inbound`, your domain, **path `^/api/v1/inbound$`**
   - service `HTTP`, URL `<NAS_IP>:8081` (the frontend container passes `/api` on to the backend)

   Every other path on this hostname has no route and gets a 404 from the tunnel; the app itself is not
   reachable from outside.
3. **Service token.** **Access controls → Service credentials → Service Tokens → Create Service Token**, name
   `family-budget-inbound`, **Non-expiring**; note the Client ID and Client Secret (shown once).
4. **Policy.** **Access controls → Policies → Add a policy**: name `family-budget-inbound-token`, action
   **Service Auth**, include **Service Token** = `family-budget-inbound`.
5. **Access application.** **Access controls → Applications → Create new application → Public DNS**: subdomain
   `budget-inbound`, your domain, path `api/v1/inbound`, policy `family-budget-inbound-token`; optionally turn on
   **401 Response for Service Auth policies**. Check both layers:
   ```bash
   # without token: 302 or 401 from Cloudflare
   curl -s -o /dev/null -w "%{http_code}\n" -X POST https://budget-inbound.<domain>/api/v1/inbound
   # with token but without the secret: 401 from the app
   curl -s -o /dev/null -w "%{http_code}\n" -X POST -H "CF-Access-Client-Id: <id>" \
     -H "CF-Access-Client-Secret: <secret>" https://budget-inbound.<domain>/api/v1/inbound
   ```
6. **Deploy the worker** from a checkout of this repository, then set its secrets from environment variables, so
   they stay out of the shell history:
   ```bash
   cd cloudflare/email-worker
   npm ci
   npx wrangler login
   npx wrangler deploy
   # APP_URL=https://budget-inbound.<domain>, INBOUND_SECRET from step 1, the token from step 3
   for name in APP_URL INBOUND_SECRET CF_ACCESS_CLIENT_ID CF_ACCESS_CLIENT_SECRET; do
     printf %s "${!name}" | npx wrangler secret put "$name"
   done
   ```
   Optional: `FALLBACK_ADDRESS`, a verified Email Routing destination outside the domain, gets a mail when the app
   can't take it (NAS down, mail over 10 MB) instead of a bounce. Mails from unregistered senders never go there.
7. **Route the address to the worker.** In the regular dashboard: your domain → **Email → Email Routing → Routing
   rules → Custom addresses → Create address** `invoice`, action **Send to a Worker**, `family-budget-inbound`.
8. **Register the addresses** you forward from in **Settings → Family** (one or more per person).
9. **Test:** forward a receipt mail from your registered mailbox to `invoice@<domain>`; it shows on the Accounts tab
   within a few seconds. A mail from an unregistered address must bounce. The first accepted mail also proves that
   Cloudflare puts its check result (`mx.cloudflare.net; … dmarc=pass`) on mails it hands to the worker: without it
   the worker rejects every mail with "Absender nicht bestätigt" (see `npx wrangler tail` while you send one).

The waiting mails are files in `data/attachments/inbox`; they are part of the attachments backup.

## Updates
New images are published as `latest` whenever a change is pushed to `main` and CI passes.
Set up [Automatic Updates](#automatic-updates) to install them nightly, or run the same script by hand:

```bash
sudo /volume1/docker/family-budget/nas-update.sh
```

Don't update with `docker-compose pull` and `up -d`: that makes no backup, can't go back, and keeps no copy of new
receipts. `sudo docker-compose up -d` on its own is for a changed setting (below), and never while
`db-backups/` has a file starting with `UPDATE-` or `UNDO-`.

Updates never change your `compose.yaml` or `.env`. When a new feature needs a setting, it is listed in the
backend's `environment:` of this repository's [`docker-compose.yml`](docker-compose.yml): add the same line to the
`environment:` of `budget-backend` in your `compose.yaml`, put the value in `.env`, and run
`sudo docker-compose up -d`. A value only in `.env` doesn't reach the app. To see which settings the backend gets
(names only, no values):

```bash
sudo docker exec budget-backend printenv | cut -d= -f1 | sort
```

## Automatic Updates

`scripts/nas-update.sh` checks for new app images and installs them. Run nightly by DSM's Task Scheduler, it:

1. backs up the database to `db-backups/` when it changed since the last backup (a consistent copy while the app
   runs, checked before it counts as a backup; it keeps at least the newest 5 and everything from the last 7 days),
2. pulls the backend and frontend images; if nothing is new, it only checks that the app is healthy and stops,
3. keeps the running images tagged as `:previous`, stops the old backend, backs up once more and takes a snapshot
   of the receipt files,
4. restarts the app and waits until the backend is healthy and the frontend leads to it,
5. if it isn't within 5 minutes, [puts the old images, the database and deleted receipt files
   back](#rolling-back-an-update),

logging to `logs/update.log`. An update that was cut off (a power cut) is finished or undone by the next run. A run
that had to undo something ends as failed, so the Task Scheduler's mail tells you. A version that was undone isn't
installed again until another one is published, or you run the script with `--force`.

Before anything is stopped it checks that `compose.yaml` still names the database and the receipt folder that are in
use: a slip there would give the app an empty database, and it would then delete the receipts as files without a
booking.

It finds the compose file by its usual names (`compose.yaml`, `docker-compose.yml`, ...) and never
changes it or `.env`. It also removes dangling (untagged) Docker images to save space, including
those of other projects on the NAS. `db-backups/` and `logs/` are readable by root only: read the log with
`sudo cat logs/update.log`, list the copies with `sudo ls db-backups`.

The database backups don't hold the receipt files: the NAS's own backup of `data/` must cover them. The snapshot
beside an update's backup (`db-backups/budget-<time>.files/`) is made of hard links: it takes no room on the NAS, is
only there to undo that update, and goes when its backup goes (a deleted receipt stays in it until then). A backup of
the NAS that includes `db-backups/` may store those files twice.

### Setup
1. Copy `scripts/nas-update.sh` into the app folder (next to `compose.yaml`) and make it executable,
   or let [`deploy-nas.sh`](#deploying-from-your-computer) upload it:
   ```bash
   sudo chmod +x /volume1/docker/family-budget/nas-update.sh
   ```
2. Run it once by hand and check that it ends with "Up to date" or "Update complete":
   ```bash
   sudo /volume1/docker/family-budget/nas-update.sh
   ```
3. In DSM, open **Control Panel → Task Scheduler → Create → Scheduled Task → User-defined script**:
   - **General**: any name (e.g. `Family Budget update`), user **root**
   - **Schedule**: daily, at a quiet time, a few minutes apart from family-chore's update (e.g. 03:45)
   - **Task Settings**: tick **Send run details by email** and **only when the script terminates abnormally**,
     and enter the command:
     ```bash
     bash /volume1/docker/family-budget/nas-update.sh
     ```

4. Add a second task for after a power cut, which would else leave a half-updated app down until the night:
   **Create → Triggered Task → User-defined script**, user **root**, event **Boot-up**, the same mail setting, and the
   command (the wait gives Docker time to start):
   ```bash
   sleep 300; bash /volume1/docker/family-budget/nas-update.sh
   ```

If the images are private, log in to the registry once **as root**, since the task runs as root:
`sudo docker login ghcr.io -u <github-user>` with a token that has `read:packages`.

### Database updates
A new version brings its database changes as migrations (`backend/app/migrations`), and the backend applies them
itself when it starts. Nothing to do by hand. `nas-update.sh` backs up the database first. The
[Go backend](#trying-the-go-backend) doesn't migrate: it needs a database at version `0024`, the current one. An
older backup (from before `0024`) is first put back and started with the last Python image, which brings it up to date.

- A database from before migrations existed is brought up to date on its first start.
- The backend's log shows a warning if old data has broken links between records (e.g. `Broken links in the database:
  budgets: 1 row`). The app still runs; report it as an issue.
- An older version doesn't understand a newer database, so a rollback also restores the backup (below).

### Rolling back an update

**A broken update undoes itself.** `nas-update.sh` puts the old images and the database from just before the update
back, brings back receipt files the new version had deleted, and the app runs as before. What the new
version had left is kept in `db-backups/`:

- `undone-<time>.sqlite.gz`: the database as the new version left it,
- `undone-files-<time>/`: the receipt files and waiting mails that are newer than the backup. The old database doesn't
  know them, so the app deletes them from `data/attachments/` within a day; these copies are all that is left of them.
- `undone-before-<time>/`: the receipt files as they were before the update, also uploads nobody had booked yet, which
  the app deletes after a day.

Nothing deletes `undone-files-…` and `undone-before-…`: delete them yourself once you don't need them.

To get such a receipt into the app again, copy it out of `db-backups/` (root only), then upload it from your
computer: `sudo cp db-backups/undone-files-<time>/<name> /volume1/<your share>/receipt` and
`sudo chmod 644 /volume1/<your share>/receipt`. The files have no ending: `file <name>` says what each one is (add
`.jpg`, `.pdf` or `.eml`).

**If the log says `THE UNDO STOPPED`** (the copies couldn't be made, e.g. the disk is full, `compose.yaml` names
other data, or the receipt folder was replaced by a link): the database is not changed and nothing is lost, but the app
is stopped. Remove the cause, then run the script again; it finishes the undo. Don't start the app yourself: a healthy app that someone has started is left as it
is, and nothing is restored.

**If it says `Docker doesn't answer`**, nothing needs doing: the next run finishes.

#### If the log says `THE ROLLBACK FAILED TOO`

Also for `an earlier update couldn't be undone`. The message names the backup from just before the update and the
images from before. Do these steps in this order, and delete nothing else.

Receipts: once the old version runs, it deletes within a day the files its database doesn't know. Those newer than
the backup are then only in your copy from step 2 (`data/attachments`). Those the new version deleted are in
`db-backups/undone-before-<time>/` or `db-backups/budget-<time>.files/` (the time of the backup).

1. **Turn off** the nightly task and the boot-up task.
2. Copy the whole app folder:
   ```bash
   sudo cp -a /volume1/docker/family-budget /volume1/docker/family-budget-copy-$(date +%Y%m%d-%H%M)
   ```
3. Give each image named in the message its name back (once for each, with the id and the name from the message):
   ```bash
   sudo docker tag ID_FROM_THE_MESSAGE IMAGE_NAME_IN_COMPOSE_YAML
   ```
4. Put the database back. The backup is unpacked beside it and replaces it only if it is whole:
   ```bash
   cd /volume1/docker/family-budget
   sudo docker stop budget-backend
   sudo sh -c 'cp -p data/budget.db data/restored.db &&
       gunzip -c db-backups/BACKUP_FROM_THE_MESSAGE.sqlite.gz > data/restored.db &&
       rm -f data/budget.db-journal data/budget.db-wal data/budget.db-shm &&
       mv data/restored.db data/budget.db'
   ```
5. Start the previous version:
   ```bash
   cd /volume1/docker/family-budget
   sudo docker-compose up -d
   sudo docker restart budget-frontend
   ```
6. Check the app, then delete the file that holds the updates back:
   ```bash
   cd /volume1/docker/family-budget
   sudo rm db-backups/UNDO-FAILED.txt
   ```
7. **Turn on** both tasks again.

#### A version that is healthy but behaves wrongly

You can change it back by the [image name](#the-way-back) (Python and
Go), which keeps the database with everything entered since. To go back to the previous version of the same backend,
first **turn off both tasks** (nightly and boot-up), then point its name at the previous image and recreate it:

```bash
cd /volume1/docker/family-budget
sudo docker tag ghcr.io/frankandreas/family-budget-dashboard/backend:previous ghcr.io/frankandreas/family-budget-dashboard/backend:latest
sudo docker-compose up -d backend
sudo docker restart budget-frontend
```

(`backend-go` instead of `backend` in both names for the Go backend. Right after a switch between Python and Go,
`:previous` under the new name is the other backend: use [the way back](#the-way-back) then.) This keeps the database,
too. Turn the tasks on again once a fixed version is published.

**Restoring a database backup** throws away everything entered since, so it is the last resort, for damaged data.
Copy the receipt files first: the app deletes those the old database doesn't know.

```bash
cd /volume1/docker/family-budget
sudo docker stop budget-backend
sudo cp -a data/attachments db-backups/attachments-before-restore-$(date +%Y%m%d-%H%M)
# The backup is unpacked next to the database and replaces it only if it is whole: after an error from gunzip the
# database is as it was; take an older backup then. Files that a killed container left beside the database go too:
# SQLite would apply them to the restored one.
sudo sh -c 'cp -p data/budget.db data/restored.db &&
    gunzip -c db-backups/budget-YYYYMMDD-HHMMSS.sqlite.gz > data/restored.db &&
    rm -f data/budget.db-journal data/budget.db-wal data/budget.db-shm &&
    mv data/restored.db data/budget.db'
sudo docker start budget-backend
sudo docker restart budget-frontend
```

### Deploying from your computer
To install the latest version right away, or to roll out a new version of `nas-update.sh`, run from a
checkout of this repository:

```bash
cp .deploy.env.example .deploy.env   # once; then set NAS_HOST and NAS_DIR in it
scripts/deploy-nas.sh
```

It shows how the NAS's `nas-update.sh` differs from the repository's, uploads it after you confirm, and
runs the update. Add `--force` to restart the app even without a new version, e.g. after editing the
compose file on the NAS. The compose file and `.env` belong to your deployment and are never copied.

- Connect once by hand (`ssh user@<NAS_IP>`) to verify and accept the NAS's host key; the script never
  accepts unknown keys.
- **Password:** without further setup, ssh and sudo ask for it. To avoid typing it, set `NAS_PASS_CMD` in
  `.deploy.env` to a command that prints it, e.g. `NAS_PASS_CMD=pass show nas` for the
  [pass](https://www.passwordstore.org/) password manager. The password is piped straight to ssh and
  `sudo` and never stored, shown or logged.
- `.deploy.env` is gitignored, so your NAS address stays out of the repository.

## Trying the Go backend

The same app also exists as a Go backend (image `backend-go`), which needs much less memory. It uses the same database,
the same receipt files and the same `.env`, so you can switch back at any time.

Only you can do these steps (they need your GitHub account and the NAS):

1. **Make the image public.** After the change is merged and CI is green: GitHub → your profile → **Packages** →
   `family-budget-dashboard/backend-go` → **Package settings** → **Change visibility** → **Public**.
   *You see:* the package says **Public**. (If you keep it private, the NAS needs `sudo docker login ghcr.io`, see
   [Setup](#setup).)
2. **Take a note** of each account's balance in the app, and of the number of receipts waiting in the inbox.
   *You see:* your note, to compare with in step 7.
3. **Turn off both tasks** (**Task Scheduler**: untick the nightly task and the boot-up task) until the switch is
   done. Then, with `compose.yaml` still unchanged, **run `scripts/deploy-nas.sh`** on your computer (from an
   up-to-date `main`): it uploads the new update script and runs it, which backs the database up as it is now.
   *You see:* the diff of `nas-update.sh` to confirm, then `Database backup: …` (no such line if nothing was entered
   since the last backup: that one is current then) and at the end `Up to date` or `Update complete`. If it says
   `FAILED`, stop here and tick both tasks again.

   **At once, keep a copy from before Go**, which no nightly run deletes (the other backups are gone after about a
   week). On the NAS; the app is stopped for the moment of the copy, and the receipt files are hard links that take no
   room. If `db-backups/before-go-files` exists from an earlier try, rename it first (else the copy goes inside it):
   ```bash
   cd /volume1/docker/family-budget
   sudo docker stop budget-backend
   sudo cp -al data/attachments db-backups/before-go-files
   sudo sh -c 'cp "$(ls -1t db-backups/budget-*.sqlite.gz | head -n1)" db-backups/before-go.sqlite.gz'
   sudo docker start budget-backend
   sudo docker restart budget-frontend
   ```
   Delete both when the trial is over. *You see:* `sudo ls db-backups` lists `before-go-files` and
   `before-go.sqlite.gz`, and the app is back.
4. **Edit `compose.yaml` on the NAS once.** Three changes in the `backend:` part, nothing else:
   ```yaml
       image: ghcr.io/frankandreas/family-budget-dashboard/backend-go:latest
   ```
   ```yaml
       environment:
         - GOMEMLIMIT=64MiB        # a new line beside the others
   ```
   ```yaml
       healthcheck:
         test: [ "CMD-SHELL", "family-budget healthcheck 2>/dev/null || python3 -c 'import urllib.request; urllib.request.urlopen(\"http://localhost:8000/health\")' 2>/dev/null || exit 1" ]
   ```
   Keep the indentation of the file. If the backend or the frontend has a `build:` line, delete it.
   *You see:* `sudo docker-compose config -q` in the app folder prints nothing.
5. **Run `scripts/deploy-nas.sh`** again. *You see:* `nas-update.sh: unchanged`, `Updating: backend …` and at the
   end `Update complete, backend healthy`. If it says `Up to date`, the file on the NAS wasn't changed. If it says
   `rolled back`, the old app runs again with your data: keep the log (`sudo cat logs/update.log`), change the image
   line back to `…/backend:latest`, do step 6 and stop there.
6. **Turn both tasks on again**, however step 5 ended; only after `THE ROLLBACK FAILED TOO` do its own steps first (see
   "Rolling back"). *You see:* both ticked in **Task Scheduler**.
7. **Check the app:**
   - [ ] log in on a phone and on a computer; *you see:* the same balances as in your note
   - [ ] book something, and split a booking; *you see:* both in the list
   - [ ] import a bank file and a Migros file that are already imported; *you see:* the preview shows every line as known
   - [ ] scan photos of a few real receipts and book one; *you see:* all articles with their prices
   - [ ] open a PDF receipt and a mail attached to a booking; *you see:* both open (a mail is downloaded)
   - [ ] upload a scanned PDF of several pages, and a short bill with text printed sideways along its edge; *you see:*
     articles and prices still together
   - [ ] forward one receipt mail from each person's mail program; *you see:* each in the inbox (a refused one bounces:
     report it)
   - [ ] memory: `sudo docker stats --no-stream budget-backend`; *you see:* far less than Python's (note the number)
   - [ ] next morning: `sudo cat logs/update.log` and `sudo docker logs budget-backend`; *you see:* `Up to date`, no errors

### The way back

Change the image line in `compose.yaml` back to `…/backend:latest` and run `scripts/deploy-nas.sh` (or the script on
the NAS). The healthcheck line and `GOMEMLIMIT` can stay. Python goes on with everything entered with Go: going back
by the image name **never restores a database**. *You see:* `Updating: backend` and `Update complete, backend healthy`.

### Never

- **Never switch with `docker-compose up` or in Container Manager.** Change the image name, then run the script. Only
  the script backs up first, can go back, and keeps new receipts.
- Never start the app by hand while `db-backups/` has a file starting with `UPDATE-` or `UNDO-`.
- Never delete `data/attachments/`, `db-backups/before-go…`, `db-backups/undone-…` or `:previous` images during the
  trial.

## Running it locally
`docker compose up -d --build` builds both images from your checkout and starts them on
`http://localhost:8081`, with the database in `./data` (create it first, owned by `PUID:PGID`
from `.env`, or run as yourself with `PUID=$(id -u)` and `PGID=$(id -g)`).

For development, run the backend with `uvicorn app.main:app --reload` in `backend/` and the
frontend with `npm run dev` in `frontend/` (http://localhost:3000) instead.

To change the database schema: change `backend/app/models.py`, then from `backend/` let Alembic compare the models
with a database at the latest version and write the migration:

```bash
rm -f /tmp/schema.db && DATABASE_URL=sqlite:////tmp/schema.db alembic upgrade head
DATABASE_URL=sqlite:////tmp/schema.db alembic revision --autogenerate -m "what changed"
```

Check the generated file in `app/migrations/versions/`, and add a test in `tests/test_database.py` if it moves data.

## Troubleshooting

| Symptom | Cause | Fix |
|---|---|---|
| `budget-backend` restarts with *unable to open database file* | `data/` doesn't belong to `PUID:PGID`, or the IDs in `.env` are wrong (check with `id <user>`) | Fix `.env` or `sudo chown -R <PUID>:<PGID> data`, then `sudo docker-compose up -d` and `sudo docker restart budget-frontend` |
| The app keeps sending you to the family hub, or the hub sends you back to its start page | The app isn't opened at `https://budget.local.<domain>`, or the hub's `COOKIE_DOMAIN` is missing in its `.env` | Open the app at its `local.<domain>` address; check the hub's `COOKIE_DOMAIN=local.<domain>` |
| *No access* after logging in | The hub doesn't list the person for the app | In the hub, **Einstellungen → Apps**: the tile needs the key `budget` and the person ticked |
| *The family hub can't be reached* | `HUB_URL` is wrong or the hub is down | Check `HUB_URL` in the backend's environment (`sudo docker exec budget-backend env \| grep HUB`) and the hub's container |
| *Bind for 0.0.0.0:8081 failed: port is already allocated* | Another app uses the port | Set another `PORT` in `.env` |
| Email from Task Scheduler: *up to date, but the app is not healthy* | The app keeps failing without an update, e.g. after a change to `.env` (wrong `PUID`/`PGID`) | `sudo cat logs/update.log`, fix the cause, then `sudo docker-compose up -d` and `sudo docker restart budget-frontend` |
| Email: *app not healthy after …s: rolling back* | A new version fails to start | Nothing to do if it ends with *rolled back to the previous version, which is healthy*; see [rolling back](#rolling-back-an-update) otherwise |
| Email: *was tried before and undone* | The newest version is the one that failed | Comes each night until a fixed version is published; `sudo ./nas-update.sh --force` tries it again |
| Email: *compose.yaml names other data* | A slip in `compose.yaml` (`DATABASE_URL`, `ATTACHMENTS_DIR` or the `./data` volume) | Put the line back as the message says; nothing was changed |
| Email: *receipt files from before the update are gone* | The new version deleted receipts | Look into the folder the message names (`sudo ls`); keep it and report an issue |
| `http://<name>.local.<domain>` shows *Welcome to Synology Web Station* | The reverse proxy entries listen on HTTPS only; plain HTTP lands on Web Station | Type `https://`; with **Enable HSTS** the browser does it by itself after the first visit |
| *400 The plain HTTP request was sent to HTTPS port* on `nas.local.<domain>` | The reverse proxy talks HTTP to DSM's HTTPS port 5001 | Set the entry's destination protocol to **HTTPS** |
| `nslookup <name>.local.<domain>` says *NXDOMAIN* | The DNS record is named `local` instead of `*.local` | Rename it to `*.local` |
