#!/usr/bin/env bash
# Tests scripts/nas-update.sh with real containers: the switch between the old Python and the Go backend, updates that go
# wrong, power cuts, and nights without news. Each case looks at the running image, the people in the database, the
# receipt files and the exit code. All data is invented.
#   scripts/test-nas-update.sh [case...]      (default: all; the names are at the end of this file)
# PART=2/3: only the second of three parts (they can run at once, each with a PORT of its own).
# GO_IMAGE: the backend's image to use instead of building it (backend/Dockerfile); PYTHON_IMAGE: the Python backend's
# (default: the last one published, which is pulled); NAS_UPDATE: another script to test;
# COMPOSE_V1=1: with docker-compose 1.29 (from its Docker image), as on an older DSM, instead of "docker compose". It can't
# replace containers on Docker 25 or newer, so this needs an older one, such as the image docker:20.10-dind.
#
# Needs Docker, curl and python3; not to be run as root. Everything has names of this run alone: the compose project, the
# containers, the images (<run>/...) and a temporary folder; the app answers on 127.0.0.1:8137 only (PORT). All of it is
# removed at the end, also after a failure. The script under test runs "docker" through a stand-in (below) that pulls
# nothing, prunes nothing and never looks for a container of the real app.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
script="$(realpath "${NAS_UPDATE:-$root/scripts/nas-update.sh}")"
port="${PORT:-8137}"
run="budget-update-test-$$"
app_url="http://127.0.0.1:$port"

if (exec 3<>"/dev/tcp/127.0.0.1/$port") 2>/dev/null; then
    echo "port $port is taken" >&2
    exit 1
fi
tmp=""
# Each run of the script is a session of its own (setsid): its parts have process groups of their own, which a Ctrl-C
# here doesn't reach. None may live on once the stand-in for "docker" is gone: it would find the real one
kill_scripts() {
    local session
    [ -n "$tmp" ] && [ -e "$tmp/sessions" ] || return 0
    while read -r session; do
        while pkill -KILL -s "$session" 2>/dev/null; do sleep 0.1; done
    done < "$tmp/sessions"
}
remove_containers() { # not "compose down": a case may have left a compose file with a mistake
    local things
    things=$(docker ps -aq --filter "label=com.docker.compose.project=$run")
    # shellcheck disable=SC2086  # ids, split on purpose
    [ -z "$things" ] || docker rm -f $things >/dev/null 2>&1 || true
}
cleanup() {
    local things
    trap '' INT TERM    # a second one must not leave half of it
    kill_scripts
    docker rm -f "$run-script" >/dev/null 2>&1 || true
    remove_containers
    docker network rm "${run}_default" >/dev/null 2>&1 || true
    # What a run as root has left in the app folder is given back first, else it couldn't be removed (also when a
    # case has failed half way)
    [ -z "$tmp" ] || ! docker image inspect "$run/script" >/dev/null 2>&1 \
        || docker run --rm --name "$run-script" -v "$tmp:/t" --entrypoint chown "$run/script" -R "$(id -u):$(id -g)" /t >/dev/null 2>&1 || true
    things=$(docker images --format '{{.Repository}}:{{.Tag}}' --filter "reference=$run/*")
    # shellcheck disable=SC2086
    [ -z "$things" ] || docker rmi $things >/dev/null 2>&1 || true
    [ -z "$tmp" ] || { chmod -R u+rwX "$tmp" 2>/dev/null || true; rm -rf "$tmp"; }
}
# Before the first build, so a failure from here on leaves nothing
trap cleanup EXIT
trap 'exit 130' INT TERM
tmp="$(mktemp -d)"
app="$tmp/$run"    # the app folder; compose names the project after it
bin="$tmp/bin"
mkdir -p "$app" "$bin"

# --- images --------------------------------------------------------------------------------------------------------
# Each has a name that stays; the names in the compose file are moved between them, as a pull does.

image_id() { docker image inspect -f '{{.Id}}' "$1"; }
take() { # <name> <image given or empty> <folder with the Dockerfile, which is also the build context>
    if [ -n "$2" ]; then docker tag "$2" "$run/$1"; else docker build -q -t "$run/$1" "$root/$3" >/dev/null; fi
}
echo "== Images"
# The way back from Go (README_DOCKER.md, "The backend image is Go"); it stays on this machine after the test
python_image="${PYTHON_IMAGE:-ghcr.io/frankandreas/family-budget-dashboard/backend:main-724f40d}"
docker image inspect "$python_image" >/dev/null 2>&1 || docker pull -q "$python_image" >/dev/null
take python "$python_image"
take go "${GO_IMAGE:-}" backend
# A newer Python backend
printf 'FROM %s\nLABEL version=two\n' "$run/python" | docker build -q -t "$run/python-two" - >/dev/null
# The frontend's nginx with its real settings, without the page
nginx="$(sed -n 's/^FROM \(nginx[^ ]*\).*/\1/p' "$root/frontend/Dockerfile")"
mkdir "$tmp/nginx"
cp "$root/frontend/nginx.conf" "$root/frontend/security-headers.conf" "$tmp/nginx/"
for version in one two; do
    docker build -q -t "$run/frontend-$version" -f - "$tmp/nginx" >/dev/null <<EOF
FROM $nginx
LABEL version=$version
COPY nginx.conf /etc/nginx/conf.d/default.conf
COPY security-headers.conf /etc/nginx/security-headers.conf
EOF
done
# A frontend whose nginx ends at once, again and again
docker build -q -t "$run/frontend-broken" - >/dev/null <<EOF
FROM $run/frontend-two
USER root
RUN echo "no nginx setting" > /etc/nginx/conf.d/default.conf
USER nginx
EOF
# Go backends that never get healthy, after they have taken two receipts: "rename" changes a person and then answers on
# another port, "big" the same with a large receipt, "wreck" overwrites the database, "crash" ends at once
mkdir "$tmp/broken"
cat > "$tmp/broken/broken.sh" <<'EOF'
file="${DATABASE_URL#sqlite:///}"
receipts="${file%/*}/attachments"
change() { perl -0777 -e 'open F, "+<", $ARGV[0] or die; binmode F; $_ = <F>; '"$1"'; seek F, 0, 0; print F $_; close F' "$file"; }
take_receipts() {
    mkdir -p "$receipts/inbox"
    [ -e "$receipts/go-new" ] || echo "a receipt the new version took" > "$receipts/go-new"
    [ -e "$receipts/inbox/go-mail" ] || echo "a mail the new version received" > "$receipts/inbox/go-mail"
}
# Deletes what was there before: a booked receipt, the waiting mails with their folder; changes another file
delete_receipts() {
    rm -rf "$receipts/Annika-receipt" "$receipts/inbox"
    [ ! -e "$receipts/changed" ] || { rm "$receipts/changed"; echo "written by the new version" > "$receipts/changed"; }
    mkdir -p "$receipts/@eaDir" && echo "a thumbnail of the NAS" > "$receipts/@eaDir/thumb"
}
# Links in the places of what was there, which lead out of the data folder as seen from the NAS
plant_links() {
    rm -rf "$receipts/Annika-receipt" "$receipts/inbox" "$receipts/changed"
    ln -s ../../outside-file "$receipts/Annika-receipt"
    ln -s ../../outside-folder "$receipts/inbox"
    ln -s ../../outside-file "$receipts/changed.partial"
}
case "$1" in
    rename) take_receipts; change 's/Annika/Kaputt/g'; exec family-budget serve --port 8009 ;;
    delete) delete_receipts; change 's/Annika/Kaputt/g'; exec family-budget serve --port 8009 ;;
    tidy) rm -f "$receipts"/old-1; exec family-budget serve ;;
    purge) rm -f "$receipts"/old-*; exec family-budget serve ;;
    big) head -c 400000 /dev/urandom > "$receipts/go-big"; take_receipts; change 's/Annika/Kaputt/g'; exec family-budget serve --port 8009 ;;
    wreck) take_receipts; change '$_ = "x" x length'; exec sleep 600 ;;
    crash) exit 1 ;;
    link) plant_links; change 's/Annika/Kaputt/g'; exec family-budget serve --port 8009 ;;
    linkfolder) mv "$receipts" "$receipts-away"; ln -s ../outside-folder "$receipts"; change 's/Annika/Kaputt/g'
        exec family-budget serve --port 8009 ;;
esac
EOF
for how in rename big delete tidy purge wreck crash link linkfolder; do
    docker build -q -t "$run/go-$how" -f - "$tmp/broken" >/dev/null <<EOF
FROM $run/go
COPY broken.sh /broken.sh
ENTRYPOINT ["sh", "/broken.sh"]
CMD ["$how"]
EOF
done

# A Go backend that is healthy until there is a file "break" in the data folder, as one that fails some time later
printf '%s\n' '[ ! -e ./data/break ] || exec sleep 600' 'exec family-budget serve' > "$tmp/broken/flaky.sh"
docker build -q -t "$run/go-flaky" -f - "$tmp/broken" >/dev/null <<EOF
FROM $run/go
COPY flaky.sh /flaky.sh
ENTRYPOINT ["sh", "/flaky.sh"]
CMD []
EOF

# --- the healthcheck -------------------------------------------------------------------------------------------------
# README_DOCKER.md ("The backend image is Go") gives the compose file's line, to copy to the NAS
both_test=$(grep -o 'test: \[ "CMD-SHELL", "family-budget healthcheck .*' "$root/README_DOCKER.md" | head -n1 || true)
if [ -z "$both_test" ] || ! grep -qF "$both_test" "$root/docker-compose.yml"; then
    echo "the healthcheck line isn't the same in README_DOCKER.md and docker-compose.yml, or is missing" >&2
    exit 1
fi

# --- docker and a few tools, as the script sees them -----------------------------------------------------------------
# The file "fault" says what goes wrong in this run of the script.

# "cut <n> <pattern>": at the nth call like this one, everything of the script dies at once, as when the power fails
cat > "$bin/noted" <<EOF
tmp="$tmp" run="$run"
EOF
cat >> "$bin/noted" <<'EOF'
fault=$(cat "$tmp/fault" 2>/dev/null)
called="$(basename "$0") $*"
line="${called%%$'\n'*}"
printf '%s\n' "$line" >> "$tmp/calls"
read -r what count pattern <<<"$fault"
if [ "$what" = cut ] && [[ "$line" =~ $pattern ]] && [ "$(grep -cE -- "$pattern" "$tmp/calls")" = "$count" ]; then
    read -r _ _ _ _ group _ < "/proc/$$/stat"
    kill -9 -- "-$(cat "$tmp/group")" "-$group"
fi
EOF
real_docker="$(command -v docker)"
cat > "$bin/docker" <<EOF
#!/usr/bin/env bash
. "\$(dirname "\$(readlink -f "\$0")")/noted"
docker="$real_docker" v1="${COMPOSE_V1:-}" api="$(docker version -f '{{.Server.APIVersion}}')"
EOF
cat >> "$bin/docker" <<'EOF'
# The script looks for the app's container by name when compose finds none: only ever this run's
args=()
for arg in "$@"; do args+=("${arg/name=^budget-backend\$/name=^$run-backend\$}"); done
set -- "${args[@]}"
real() {
    if [ "$(basename "$0")" = docker-compose ]; then
        exec "$docker" run --rm -i -v /var/run/docker.sock:/var/run/docker.sock -v "$tmp:$tmp" -w "$PWD" \
            -e COMPOSE_API_VERSION=auto -e DOCKER_API_VERSION="$api" -e COMPOSE_PROJECT_NAME docker/compose:1.29.2 "$@"
    fi
    exec "$docker" "$@"
}
if [ -n "$v1" ] && [ "$1" = compose ]; then echo "docker: 'compose' is not a docker command" >&2; exit 1; fi
# Docker goes away, from the call like "gone-at <pattern>" on, or after the one like "gone-after <pattern>"
gone() { echo "Cannot connect to the Docker daemon" >&2; exit 1; }
[ ! -e "$tmp/gone" ] || gone
read -r what pattern_of_gone <<<"$fault"
if [ "$what" = gone-at ] && [[ "$line" =~ $pattern_of_gone ]]; then touch "$tmp/gone"; gone; fi
if [ "$what" = gone-after ] && [[ "$line" =~ $pattern_of_gone ]]; then (real "$@"); touch "$tmp/gone"; exit 0; fi
case "$fault:$called" in
    # Compose fails once, without having done anything
    up-fails-once:*"compose up -d "*)
        if [ ! -e "$tmp/moved" ]; then touch "$tmp/moved"; echo "made to fail" >&2; exit 1; fi ;;
    # The family gets to use the new version, then restarting the frontend fails: "used-restart-fails <frontend> <url>"
    used-restart-fails*"compose restart frontend")
        "$docker" restart "$count" >/dev/null && "$tmp/send-mail" used "$pattern" wait
        echo "made to fail" >&2
        exit 1 ;;
    pull-fails:*" pull --quiet "*) echo "made to fail" >&2; exit 1 ;;
    stop-fails:*"compose stop backend") echo "made to fail" >&2; exit 1 ;;
    # The disk is full from the moment the database should be put back
    disk-fills:*" compose run "*"exec family-budget restore -"*)
        cat >/dev/null
        for folder in db-backups logs; do head -c 1000000 /dev/zero > "$PWD/$folder/filler"; done 2>/dev/null
        exit 1 ;;
    # A new image comes with the pull: "publishes <image> <name>"
    publishes*" pull --quiet "*) exec "$docker" tag "$count" "$pattern" ;;
    # Every copy of the database is cut off without an error, once the undo has begun
    copies-cut:"docker run "*"--volumes-from"*)
        if [ -e "$PWD/db-backups/UPDATE-UNDOING.txt" ]; then (real "$@") | head -c 5000; exit 0; fi ;;
    # The images are only on this machine
    *" pull --quiet "*) exit 0 ;;
    # Would remove other projects' images as well
    *" image prune "*) exit 0 ;;
    # A copy cut off without an error: in the first backup, or in the one from the stopped backend
    cut-backup:*" exec "*"backup -"*) (real "$@") | head -c 20000; exit 0 ;;
    cut-second-backup:"docker run "*"--volumes-from"*"backup -"*) (real "$@") | head -c 20000; exit 0 ;;
    # The same, but only the first time
    cut-backup-once:*" exec "*"backup -"* | cut-second-backup-once:"docker run "*"--volumes-from"*"backup -"*)
        if mkdir "$tmp/cut-once" 2>/dev/null; then (real "$@") | head -c 20000; exit 0; fi ;;
    # The backend ends while the first backup is made in its container, which Docker reports by the exit code alone
    exec-dies:"docker exec "*"backup -"*) head -c 5000 /dev/zero; exit 137 ;;
    # Another app's database, and one with a page overwritten: both whole, as far as their size goes
    foreign-backup:*" exec "*"backup -"*) exec cat "$tmp/foreign.db" ;;
    damaged-backup:*" exec "*"backup -"*)
        (real "$@") | python3 -I -c 'import sys; d = bytearray(sys.stdin.buffer.read()); d[8192:12288] = b"\xff" * 4096; sys.stdout.buffer.write(d)'
        exit 0 ;;
    restore-fails:*" compose run "*"exec family-budget restore -"*) cat >/dev/null; echo "made to fail" >&2; exit 1 ;;
    # Someone books with a receipt after the first backup
    late-write:"docker stop "*) "$tmp/late-write" >&2 ;;
esac
real "$@"
EOF
chmod +x "$bin/docker"
[ -z "${COMPOSE_V1:-}" ] || ln -s docker "$bin/docker-compose"
# cp, mv, rm and sync: cut off by a power cut, or made to fail
for tool in cp mv rm sync ln; do
    cat > "$bin/$tool" <<'EOF'
#!/usr/bin/env bash
. "$(dirname "$0")/noted"
PATH=${PATH#*:}    # without this folder
tool=$(basename "$0")
case "$fault:$tool $*" in
    # A folder nothing can be removed from, when the update is over
    marker-stays:"rm "*UPDATE-*) echo "made to fail" >&2; exit 1 ;;
    # A receipt that can't be read, one that arrives short, and a NAS that won't carry over time and owner
    cp-fails:"cp "*.undone-files.partial*) echo "made to fail" >&2; exit 1 ;;
    cp-short:"cp "*.undone-files.partial*) command cp "$@" && truncate -s 3 "${@: -1}"; exit ;;
    cp-p-refused:"cp -p "*.undone-files.partial*) echo "made to fail" >&2; exit 1 ;;
    # The NAS makes a folder of its own in the copy while it is made
    eadir:"cp "*.undone-files.partial*) copy="${@: -1}"; mkdir -p "${copy%/*}/@eaDir" && echo thumb > "${copy%/*}/@eaDir/thumb" ;;
    # No hard links, as between two shared folders; and no copy either
    no-links:"cp -al "*) echo "made to fail" >&2; exit 1 ;;
    no-ln:"ln -f "*) echo "made to fail" >&2; exit 1 ;;
    no-snapshot:"cp -a"*.files.partial*) echo "made to fail" >&2; exit 1 ;;
esac
exec "$tool" "$@"
EOF
    chmod +x "$bin/$tool"
done
# The stamp of copies made in the same second: with the fault "same-second" every copy of an undo gets this one
cat > "$bin/date" <<EOF
#!/usr/bin/env bash
if [ "\$(cat "$tmp/fault" 2>/dev/null)" = same-second ] && [ "\$*" = "+%Y%m%d-%H%M%S" ] && [ -e "\$PWD/db-backups/UPDATE-UNDOING.txt" ]; then
    echo 20260101-101010
    exit
fi
PATH=\${PATH#*:}
exec date "\$@"
EOF
chmod +x "$bin/date"
# The same for a script that runs in a container with BusyBox's tools (the cases there), which has its docker elsewhere
# and keeps those tools
mkdir "$bin-in-container"
cp "$bin/docker" "$bin/noted" "$bin-in-container/"
sed -i 's|^docker="[^"]*"|docker=/usr/local/bin/docker|' "$bin-in-container/docker"

# --- the app ----------------------------------------------------------------------------------------------------------
# People are rows of the users table (username), receipts files under data/attachments with their row, written through
# the files themselves as the family's data is.

cat > "$tmp/add-person" <<EOF
#!/usr/bin/env bash
# add-person <name>: written into the database, while the backend runs, with a mail address
exec python3 -I -c '
import sqlite3, sys, uuid
db = sqlite3.connect(sys.argv[1], timeout=20)
person = str(uuid.uuid4())
db.execute("INSERT INTO users (id, username, role, is_active) VALUES (?, ?, ?, ?)", (person, sys.argv[2], "CHILD", 1))
db.execute("INSERT INTO user_emails (id, user_id, address) VALUES (?, ?, ?)", (str(uuid.uuid4()), person, sys.argv[2].lower() + "@example.org"))
db.commit()
' "$app/data/budget.db" "\$1"
EOF
cat > "$tmp/add-receipt" <<EOF
#!/usr/bin/env bash
# add-receipt <name>: a booked-to-be receipt and a waiting mail, each a file with its row, as the backend takes them
set -e
mkdir -p "$app/data/attachments/inbox"
echo "the receipt of \$1" > "$app/data/attachments/\$1-receipt"
echo "the mail of \$1" > "$app/data/attachments/inbox/\$1-mail"
exec python3 -I -c '
import datetime, sqlite3, sys
db = sqlite3.connect(sys.argv[1], timeout=20)
now = datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%d %H:%M:%S.%f")
db.execute("INSERT INTO attachments (id, filename, content_type, size, sha256, created_at) VALUES (?, ?, ?, ?, ?, ?)",
           (sys.argv[2] + "-receipt", "beleg.jpg", "image/jpeg", 1, sys.argv[2] + "-r", now))
db.execute("INSERT INTO inbox_mails (id, from_addr, subject, received_at, message_id, attachment_names, size, sha256) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
           (sys.argv[2] + "-mail", "shop@example.org", "Beleg", now, sys.argv[2], "[]", 1, sys.argv[2] + "-m"))
db.commit()
' "$app/data/budget.db" "\$1"
EOF
printf '#!/usr/bin/env bash\n"%s/add-person" Late && exec "%s/add-receipt" Late\n' "$tmp" "$tmp" > "$tmp/late-write"
# send-mail <message id> <the app's address> [wait]: a mail comes in as from outside, through the frontend, and is stored.
# From Annika: the app takes mails of the family only
cat > "$tmp/send-mail" <<'EOF'
#!/usr/bin/env bash
if [ -n "${3:-}" ]; then
    for _ in $(seq 60); do
        curl -fs -o /dev/null --max-time 5 --noproxy '*' "$2/api/v1/categories" && break
        sleep 0.5
    done
fi
printf 'From: Annika <annika@example.org>\r\nTo: beleg@example.org\r\nSubject: Beleg\r\nMessage-ID: <%s@example.org>\r\n\r\nGuten Tag\r\n' "$1" \
    | curl -fsS -o /dev/null --max-time 10 --noproxy '*' -H 'X-Inbound-Secret: invented-secret' --data-binary @- "$2/api/v1/inbound"
EOF
chmod +x "$tmp/add-person" "$tmp/add-receipt" "$tmp/late-write" "$tmp/send-mail"
python3 -I -c 'import sqlite3, sys; db = sqlite3.connect(sys.argv[1]); db.execute("CREATE TABLE alembic_version (version_num TEXT)"); db.execute("CREATE TABLE recipes (name TEXT)"); db.commit()' "$tmp/foreign.db"

compose() { # the same one as the script's: each would replace the other's containers
    local command=("$bin/docker" compose)
    [ -z "${COMPOSE_V1:-}" ] || command=("$bin/docker-compose")
    (cd "$app" && "${command[@]}" -p "$run" "$@")
}
container() { docker inspect -f "$2" "$run-$1"; }
people() { # the names in the database, once the app answers through nginx
    local code until=$((SECONDS + 30))
    while [ $SECONDS -lt $until ]; do
        code=$(curl -s -o /dev/null -w '%{http_code}' --max-time 5 --noproxy '*' "$app_url/api/v1/categories" 2>/dev/null) || code=0
        if [ "$code" = 200 ]; then
            people_stored
            return 0
        fi
        sleep 0.5
    done
    echo "(no answer)"
}
people_in() { # <a backup>
    gunzip -c "$1" > "$tmp/copy.db"
    people_stored "$tmp/copy.db"
}
people_stored() { # in the database's file (or the one given), without any backend
    python3 -I -c '
import sqlite3, sys
rows = sqlite3.connect(f"file:{sys.argv[1]}?mode=ro", uri=True).execute("SELECT username FROM users ORDER BY username")
print(*(name for name, in rows))
' "${1:-$app/data/budget.db}"
}
name_image() { sed -i "s|image: $run/backend.*|image: $run/$1:latest|" "$app/compose.yaml"; } # in the compose file
publish() { docker tag "$run/$1" "$run/$2:latest"; } # <image> <name>: the name stands for this image now

set_up() { # <image> <name>: the app folder and its names, nothing started
    echo "   - starting with $1"
    remove_containers
    [ ! -e "$app/data" ] || chmod -R u+rwX "$app" 2>/dev/null || true    # not a folder Docker made for a bind
    rm -rf "${app:?}"/* "$app/.env" "$app/.update.lock" "$tmp/fault" "$tmp/calls"
    cp "$script" "$app/nas-update.sh"
    # The repository's compose file, with names, ports and a faster healthcheck of this run; the app without a hub
    sed -e "s|ghcr.io/frankandreas/family-budget-dashboard/|$run/|" -e "s|container_name: budget-|container_name: $run-|" \
        -e '/^    build:/d' -e 's/interval: 30s/interval: 2s/' "$root/docker-compose.yml" > "$app/compose.yaml"
    printf 'INBOUND_SECRET=invented-secret\nPUID=%s\nPGID=%s\nPORT=127.0.0.1:%s\n' "$(id -u)" "$(id -g)" "$port" > "$app/.env"
    mkdir -p "$app/data"
    echo "a file of the data folder" > "$app/data/other.txt"
    publish python backend; publish go backend-go; publish frontend-one frontend
    publish "$1" "$2"
    name_image "$2"
}
until_healthy() { # as at night: the script makes the first backup in the container of a healthy backend only
    local tries=0
    until [ "$(container backend '{{.State.Health.Status}}')" = healthy ] || [ $((tries += 1)) -gt 60 ]; do sleep 0.5; done
}
start() { # <image> <name>: the app with this backend image under this name, Annika and her receipts in it
    set_up "$1" "$2"
    compose up -d >/dev/null 2>&1
    people >/dev/null
    { "$tmp/add-person" Annika && "$tmp/add-receipt" Annika; } || { docker logs --tail 40 "$run-backend" >&2; exit 1; }
    others="$(owned)"
    until_healthy
}
owned() { # what no update may touch: the data folder's other files and Annika's receipts, with owner, mode and time
    (cd "$app/data" && sha256sum other.txt attachments/Annika-receipt attachments/inbox/Annika-mail &&
        stat -c '%n %u:%g %a' . budget.db other.txt &&
        stat -c '%n %u:%g %a %Y' attachments/Annika-receipt attachments/inbox/Annika-mail &&
        stat -c '%n %u:%g %a' attachments attachments/inbox)
}
update() { # [fault] [option]...: runs the script; its output in $tmp/output, its exit code in $code
    echo "${1:-}" > "$tmp/fault"
    shift || true
    : > "$tmp/calls"
    rm -f "$tmp/gone"
    code=0
    # In a session and process group of its own, as from a terminal
    rm -rf "$tmp/cut-once"
    (cd / && PATH="$bin:$PATH" HEALTH_TIMEOUT="${timeout:-20}" BACKUP_PAUSE=0 exec setsid bash "$app/nas-update.sh" "$@") </dev/null >"$tmp/output" 2>&1 &
    echo $! > "$tmp/group"
    echo $! >> "$tmp/sessions"
    { wait $! || code=$?; } 2>/dev/null
    : > "$tmp/fault"
    rm -f "$tmp/gone"
}
receipt() { cat "$app/data/attachments/$1" 2>/dev/null || echo "(gone)"; }
snapshots() { find "$app/db-backups" -maxdepth 1 -type d -name "${1:-budget-*.files}" | wc -l; }
the_snapshot() { find "$app/db-backups" -maxdepth 1 -type d -name "$1" | sort | tail -n 1; }
listing() { # <folder>: every file and folder with owner, mode and, for files, time and content
    (cd "$1" && find . -name @eaDir -prune -o -type d -exec stat -c '%n %u:%g %a' {} + && find . -name @eaDir -prune -o -type f -exec stat -c '%n %u:%g %a %Y' {} + &&
        find . -name @eaDir -prune -o -type f -exec sha256sum {} +) | sort
}
more_receipts() { # <number>: files without a row, new enough that the sweep leaves them
    local n
    for n in $(seq "$1"); do echo "old receipt $n" > "$app/data/attachments/old-$n"; done
}
# The commands of a part of README_DOCKER.md, as they stand there: all ```bash blocks under the heading
readme_commands() { # <heading line>
    awk -v heading="$1" '
        $0 == heading { inside = 1; next }
        inside && !code && /^#+ / { exit }
        inside && /^ *```bash *$/ { code = 1; indent = index($0, "`") - 1; next }
        inside && code && /^ *``` *$/ { code = 0; next }
        inside && code { print substr($0, indent + 1) }' "$root/README_DOCKER.md"
}
follow() { # <commands> <placeholder=value>...: runs them in this run's app folder, with its names, without root
    local text=$1 pair
    shift
    for pair in "$@"; do text=${text//"${pair%%=*}"/"${pair#*=}"}; done
    text=${text//\/volume1\/docker\/family-budget/$app}
    text=${text//budget-backend/$run-backend}
    text=${text//budget-frontend/$run-frontend}
    {
        echo "set -e"
        echo "sudo() { \"\$@\"; }"
        echo "docker-compose() { (cd \"$app\" && \"$real_docker\" compose -p $run \"\$@\"); }"
        echo "$text"
    } > "$tmp/follow"
    bash "$tmp/follow" > "$tmp/followed" 2>&1 || { bad "the README's commands fail"; sed 's/^/   | /' "$tmp/followed"; }
}

failed=0
bad() { echo "   FAIL: $*"; failed=$((failed + 1)); case_failed=1; }
same() { if [ "$2" = "$3" ]; then echo "   ok: $1"; else bad "$1: $2, not $3"; fi; }
says() { if grep -qF -- "$1" "$tmp/output"; then echo "   ok: says \"$1\""; else bad "doesn't say \"$1\""; fi; }
backend_is() { same "the backend runs the image $1" "$(container backend '{{.Image}}')" "$(image_id "$run/$1")"; }
frontend_is() { same "the frontend runs the image $1" "$(container frontend '{{.Image}}')" "$(image_id "$run/$1")"; }
untouched() { same "the data folder's files and Annika's receipts are as before" "$(owned)" "$others"; }
restarts() { container backend '{{.Id}} {{.State.StartedAt}} {{.RestartCount}}'; }
started() { date -d "$(container "$1" '{{.State.StartedAt}}')" +%s%N; }
frontend_after_backend() { same "the frontend was started after the backend" "$([ "$(started frontend)" -gt "$(started backend)" ] && echo yes)" yes; }
copies() { find "$app/db-backups" -maxdepth 1 -name 'undone-*.gz' | sort | tail -n 1; } # the newest of what a new version left
folders() { find "$app/db-backups" -maxdepth 1 -name 'undone-files-*' | wc -l; }
partials() { find "$app/db-backups" -maxdepth 1 -name '.*partial*' | wc -l; }
kept() { # the receipt files in the copies, each name once
    find "$app/db-backups" -path '*/undone-files-*' -type f | sed 's|.*/undone-files-[^/]*/||' | sort -u | paste -sd ' '
}
facts() { stat -c '%u:%g %a %Y %s' "$1"; sha256sum < "$1"; } # owner, mode, time, size and content of a file
note_new() { # <file under attachments>...: what the new version took, to compare the copies with
    local name
    : > "$tmp/noted-files"
    for name in "$@"; do printf '%s|%s\n' "$name" "$(facts "$app/data/attachments/$name" | tr '\n' ' ')" >> "$tmp/noted-files"; done
}
copies_are_whole() { # as noted, in the newest folder that has each
    local name what copy
    while IFS='|' read -r name what; do
        copy=$(find "$app/db-backups" -path "*/undone-files-*/$name" | sort | tail -n 1)
        same "the copy of $name: owner, mode, time, size, content" "$([ -z "$copy" ] || facts "$copy" | tr '\n' ' ')" "$what"
    done < "$tmp/noted-files"
}
both_copied() { same "the copies hold the new version's receipts, and no others" "$(kept)" "go-new inbox/go-mail"; }
age() { touch -d "$1 ago" "${@:2}"; } # <how long> <file>...
synced_before_restore() { # a sync between the last copy made and the first step that overwrites the database
    awk '/^docker run .*backup -/ || /^cp / { synced = "no" } /^sync/ { if (synced == "no") synced = "yes" }
        /compose run .*family-budget restore -/ { print synced; exit }' "$tmp/calls"
}
mail_through_the_app() { # <message id>
    "$tmp/send-mail" "$1" "$app_url" wait || bad "the app doesn't take the mail $1"
}
mails() { # how many of them the database has
    python3 -I -c 'import sqlite3, sys; print(sqlite3.connect(f"file:{sys.argv[1]}?mode=ro", uri=True).execute("SELECT count(*) FROM inbox_mails WHERE message_id LIKE ?", ("%@example.org%",)).fetchone()[0])' "$app/data/budget.db"
}
is_open() { same "the update stays open" "$(find "$app/db-backups" -maxdepth 1 -name "UPDATE-$1.txt" | wc -l)" 1; }
nothing_left() { same "no update is still open" "$(find "$app/db-backups" -maxdepth 1 -name '*.txt' | wc -l)" 0; }
backups() { find "$app/db-backups" -maxdepth 1 -name 'budget-*.gz' | wc -l; }

# What a link in the data folder may lead to on the NAS: a file and a folder outside it, with names as in the receipts
outside() { # makes them; their state is left in $outside_was
    mkdir -p "$app/outside-folder"
    echo "outside: a file" > "$app/outside-file"
    echo "outside: in the folder" > "$app/outside-folder/Annika-mail"
    chmod 604 "$app/outside-file" "$app/outside-folder/Annika-mail"
    chmod 705 "$app/outside-folder"
    outside_was=$(outside_state)
    # Read long ago, so that reading them again shows
    touch -a -d "30 days ago" "$app/outside-file" "$app/outside-folder/Annika-mail"
    outside_read=$(outside_times)
}
outside_times() { stat -c %X "$app/outside-file" "$app/outside-folder/Annika-mail" | paste -sd ' '; }
outside_state() {
    stat -c '%n %u:%g %a' "$app/outside-file" "$app/outside-folder"
    listing "$app/outside-folder"
    cat "$app/outside-file"
}
outside_is_left_alone() {
    same "what is outside isn't read" "$(outside_times)" "$outside_read"    # before this test reads it itself
    same "nor changed" "$(outside_state)" "$outside_was"
    same "nor copied" "$(grep -rl "outside: " "$app/db-backups" | wc -l)" 0
}

# --- the cases -------------------------------------------------------------------------------------------------------

# A block under "If the log says NOTHING IS RESTORED": "frontend", "give up" or "back"
nothing_restored_commands() {
    local commands n
    commands=$(readme_commands '#### If the log says `NOTHING IS RESTORED`')
    case "$1" in frontend) n=1 ;; "give up") n=2 ;; back) n=3 ;; esac
    awk -v n="$n" '/^cd / { block++ } block == n' <<<"$commands"
}

frontend_breaks_after_a_cut() { # the new backend ran healthy and took an entry, then only the frontend broke
    local front
    for front in old new; do
        start python backend
        name_image backend-go
        [ "$front" = old ] || publish frontend-two frontend
        update "cut 1 compose restart"
        compose restart frontend >/dev/null 2>&1
        mail_through_the_app "$front"
        "$tmp/add-person" Later
        docker exec -u root "$run-frontend" sh -c 'echo "no nginx setting" > /etc/nginx/conf.d/default.conf'
        docker restart "$run-frontend" >/dev/null
        update
        same "$front frontend in the update: exit code" "$code" 1
        backend_is go
        same "what was entered stays" "$(people_stored) $(mails)" "Annika Later 1"
        if [ "$front" = old ]; then
            says "NOTHING IS RESTORED"
            says "the backend is healthy"
            says "$(find "$app/db-backups" -maxdepth 1 -name 'budget-*.gz')"
            says "$(the_snapshot 'budget-*.files')"
            is_open STARTED
            follow "$(nothing_restored_commands frontend)"
            update
            same "the frontend mended: exit code" "$code" 0
        else
            says "the frontend from before"
            says "Nothing is restored"
            frontend_is frontend-one
        fi
        same "people" "$(people) $(mails)" "Annika Later 1"
        untouched
        nothing_left
    done
}

old_used_after_a_cut() { # cut just before "compose up", the old containers started by hand and used
    local how
    for how in running "stopped again"; do
        start python backend
        publish go-rename backend-go
        name_image backend-go
        update "cut 1 compose up"
        docker start "$run-backend" "$run-frontend" >/dev/null
        mail_through_the_app "${how// /-}"
        "$tmp/add-person" Later
        [ "$how" = running ] || docker stop "$run-backend" >/dev/null
        update
        same "$how: exit code" "$code" 1
        says "was started since then"
        says "rolled back to the previous version, which is healthy"
        backend_is python
        same "what was entered stays" "$(people) $(mails)" "Annika Later 1"
        untouched
        nothing_left
    done
}

up_fails_after_a_cut() { # the new backend ran healthy and was used; the next run's "compose up" fails
    start python backend
    name_image backend-go
    update "cut 1 compose restart"
    compose restart frontend >/dev/null 2>&1
    mail_through_the_app once
    "$tmp/add-person" Later
    docker stop "$run-backend" "$run-frontend" >/dev/null
    update up-fails-once
    same "exit code" "$code" 0
    says "cut off"
    backend_is go
    same "what was entered stays" "$(people) $(mails)" "Annika Later 1"
    untouched
    nothing_left
}

used_then_backend_broke() { # it ran healthy and was used, and doesn't answer any more when the next run looks
    local where
    for where in STARTED UNDOING; do
        start python backend
        if [ "$where" = STARTED ]; then
            publish go-flaky backend-go
            name_image backend-go
            update "cut 1 compose restart"
            compose restart frontend >/dev/null 2>&1
        else
            # An undo cut off before the database is put back, and the app then started by hand
            publish go-rename backend-go
            name_image backend-go
            update "cut 1 docker tag sha256.*latest"
            publish go-flaky backend-go
            compose up -d >/dev/null 2>&1
            compose restart frontend >/dev/null 2>&1
        fi
        mail_through_the_app "$where"
        "$tmp/add-person" Later
        touch "$app/data/break"
        docker restart "$run-backend" >/dev/null
        update
        same "$where: exit code" "$code" 1
        says "NOTHING IS RESTORED"
        says "something was entered"
        same "what was entered stays" "$(mails)" 1
        is_open "$where"
        # A frontend made anew has an empty log: that the app was used is noted all the same
        follow "$(nothing_restored_commands frontend)"
        update
        same "$where, the frontend made anew: exit code" "$code" 1
        says "NOTHING IS RESTORED"
        same "what was entered still is there" "$(mails)" 1
        is_open "$where"
        rm "$app/data/break"
        docker restart "$run-backend" >/dev/null
        compose restart frontend >/dev/null 2>&1
        update
        # An update that had succeeded ends well; an undo that finds the app healthy in use says so
        same "$where, the backend mended: exit code" "$code" "$([ "$where" = STARTED ] && echo 0 || echo 1)"
        same "what was entered still stays" "$(people | grep -c Later) $(mails)" "1 1"
        nothing_left
    done
}

used_then_restart_fails() { # in the run itself: the family gets to use the new version, then a step fails
    local way backup id name
    for way in "the next night" "back by hand" "giving up"; do
        start python backend
        name_image backend-go
        update "used-restart-fails $run-frontend $app_url"
        same "exit code" "$code" 1
        says "NOTHING IS RESTORED"
        says "something was entered"
        backend_is go
        same "what was entered stays" "$(mails)" 1
        is_open STARTED
        if [ "$way" = "the next night" ]; then
            compose restart frontend >/dev/null 2>&1
            update
            same "the next night: exit code" "$code" 0
            same "people" "$(people) $(mails)" "Annika 1"
        else
            # README_DOCKER.md: with what the message names
            backup=$(sed -n 's/.*backup from just before the update: \([^ ]*\)\.sqlite\.gz.*/\1/p' "$tmp/output" | tail -n 1)
            says "$(the_snapshot 'budget-*.files')"
            while read -r id name; do
                docker tag "$id" "${name%)}"
            done < <(grep 'images from before:' "$tmp/output" | tail -n 1 | grep -o '\(backend\|frontend\) sha256:[0-9a-f]* (as [^)]*)' | sed 's/^[a-z]* \([^ ]*\) (as /\1 /')
            if [ "$way" = "giving up" ]; then
                rm "$app/data/attachments/Annika-receipt"    # as if the new version had deleted it
                follow "$(nothing_restored_commands "give up")" "BACKUP_FROM_THE_MESSAGE=${backup##*/}"
            fi
            follow "$(nothing_restored_commands back)"
            backend_is python
            if [ "$way" = "giving up" ]; then
                same "giving up: people, without what was entered" "$(people) $(mails)" "Annika 0"
                same "the newer mail is kept" "$(find "$app"/db-backups/replaced-*/attachments/inbox -type f | wc -l)" 2
            else
                same "back by hand: people, with what was entered" "$(people) $(mails)" "Annika 1"
            fi
            untouched
        fi
        nothing_left
    done
}

odd_file_names() { # a name with a line break would stop every undo half way: nothing is begun then
    local files before odd name
    start python backend
    files="$app/data/attachments"
    mkdir "$files/inbox/firma"
    for name in ' a space at both ends ' 'Zürich Bewerbung' "it's \"quoted\"" 'a $HOME and \ back'; do
        echo "the file $name" > "$files/inbox/firma/$name"
    done
    ln -s ../../Annika-receipt "$files/inbox/firma/a-link"
    before=$(listing "$files")
    publish go-delete backend-go
    name_image backend-go
    update
    same "odd names, a broken update: exit code" "$code" 1
    says "rolled back to the previous version, which is healthy"
    same "they are all back" "$(listing "$files")" "$before"
    publish go backend-go
    for odd in $'inbox/firma/secret\nname' $'inbox/firma/secret\nfolder/'; do
        if [ "${odd%/}" = "$odd" ]; then echo x > "$files/$odd"; else mkdir "$files/$odd"; fi
        before=$(restarts)
        update --force
        same "a line break: exit code" "$code" 1
        says "line break"
        says "$files/inbox/firma"
        same "the name isn't in the log" "$(grep -c secret "$tmp/output")" 0
        same "nothing is stopped" "$(restarts)" "$before"
        backend_is python
        nothing_left
        rm -rf "${files:?}/${odd%/}"
    done
    update
    same "the names mended: exit code" "$code" 0
    backend_is go
}

python_to_go() {
    start python backend
    name_image backend-go
    update late-write
    same "exit code" "$code" 0
    says "Update complete, backend healthy"
    backend_is go
    frontend_after_backend
    same "people" "$(people)" "Annika Late"
    untouched
    same "kept as backend-go:previous" "$(image_id "$run/backend-go:previous")" "$(image_id "$run/python")"
    same "GOMEMLIMIT" "$(container backend '{{range .Config.Env}}{{println .}}{{end}}' | grep GOMEM)" GOMEMLIMIT=64MiB
    same "Docker's healthcheck" "$(container backend '{{.State.Health.Status}}')" healthy
    same "no receipt files copied" "$(folders)" 0
    nothing_left
    same "one snapshot of the receipts, named like the last backup" "$(snapshots)" 1
    local snapshot
    snapshot=$(the_snapshot 'budget-*.files')
    same "beside its backup" "$([ -e "${snapshot%.files}.sqlite.gz" ] && echo yes)" yes
    same "made of hard links" "$([ "$snapshot/Annika-receipt" -ef "$app/data/attachments/Annika-receipt" ] && echo yes)" yes
    local before
    before=$(restarts)
    update
    same "the next night: exit code" "$code" 0
    says "Up to date"
    same "the next night: no restart" "$(restarts)" "$before"
}

python_to_broken_go() {
    start python backend
    publish go-rename backend-go
    name_image backend-go
    # Late is written after the first backup: the rollback must not lose them
    update late-write
    same "exit code" "$code" 1
    says "rolled back to the previous version, which is healthy"
    backend_is python
    frontend_after_backend
    same "people, with the old name" "$(people)" "Annika Late"
    same "people in the file" "$(people_stored)" "Annika Late"
    says "$(copies)"
    same "people in the copy of what the new version left" "$(people_in "$(copies)")" "Kaputt Late"
    both_copied
    same "one folder of receipt files" "$(folders)" 1
    says "$(find "$app/db-backups" -maxdepth 1 -name 'undone-files-*')"
    note_new go-new inbox/go-mail
    copies_are_whole
    same "the copy is on the disk before anything is overwritten" "$(synced_before_restore)" yes
    same "Late's receipt, older than the backup, stays where it is" "$(cat "$app/data/attachments/Late-receipt")" "the receipt of Late"
    untouched
    # The same broken image is still published the next night: not installed again
    "$tmp/add-person" Next
    local before
    before=$(restarts)
    publish go-rename backend-go
    update
    same "the next night: exit code" "$code" 1
    says "was tried before and undone"
    says "--force"
    backend_is python
    same "not even stopped" "$(restarts)" "$before"
    same "the next night: people" "$(people)" "Annika Late Next"
    # README_DOCKER.md, "Updates": "up -d" after a changed setting
    compose up -d >/dev/null 2>&1
    compose restart frontend >/dev/null 2>&1
    backend_is python
    same "after up -d: people" "$(people)" "Annika Late Next"
    publish go-rename backend-go    # the next pull
    update
    says "was tried before and undone"
    publish go-rename backend-go
    update "" --force
    same "with --force it is tried again: exit code" "$code" 1
    says "rolled back to the previous version, which is healthy"
    same "people" "$(people)" "Annika Late Next"
    # Another image is published: installed as ever
    publish go backend-go
    update
    same "a fixed image: exit code" "$code" 0
    backend_is go
    same "people" "$(people)" "Annika Late Next"
    untouched
}

python_to_wrecking_go() { # the Python image's tool must get past a file that is no database any more
    start python backend
    publish go-wreck backend-go
    name_image backend-go
    update
    same "exit code" "$code" 1
    says "rolled back to the previous version, which is healthy"
    backend_is python
    same "people" "$(people)" "Annika"
    same "copies of the damaged file" "$(find "$app/data" -name 'budget.db.damaged-*' | wc -l)" 1
    rm -f "$app"/data/budget.db.damaged-*
    both_copied
    untouched
}

go_to_python() {
    start go backend-go
    name_image backend
    update late-write
    same "exit code" "$code" 0
    backend_is python
    frontend_after_backend
    same "people" "$(people)" "Annika Late"
    untouched
    same "kept as backend:previous" "$(image_id "$run/backend:previous")" "$(image_id "$run/go")"
}

crashing_go_to_python() { # the way back from a Go backend that keeps restarting: no command can run in it
    start go backend-go
    publish go-crash backend-go
    compose up -d >/dev/null 2>&1
    name_image backend
    update
    same "exit code" "$code" 0
    backend_is python
    same "people" "$(people)" "Annika"
    untouched
}

backend_ends_during_the_backup() { # one that keeps crashing is up for moments: the backup isn't made in its container
    start python backend
    touch "$app/data/break"
    publish go-flaky backend-go
    name_image backend-go
    compose up -d >/dev/null 2>&1
    name_image backend
    update exec-dies
    same "exit code" "$code" 0
    backend_is python
    same "people" "$(people)" "Annika"
    untouched
}

go_to_broken_go() {
    start go backend-go
    publish go-rename backend-go
    update late-write
    same "exit code" "$code" 1
    says "rolled back to the previous version, which is healthy"
    backend_is go
    same "Docker's healthcheck" "$(container backend '{{.State.Health.Status}}')" healthy
    same "people, with the old name" "$(people)" "Annika Late"
    both_copied
    untouched
}

first_run_on_the_nas() { # the new script, the old compose file (Python's healthcheck only, no GOMEMLIMIT), and what
    # today's script left behind: its lock and a backup
    set_up python backend
    sed -i -e '/GOMEMLIMIT/d' -e 's/family-budget healthcheck 2>\/dev\/null || //' -e "s/ 2>\/dev\/null || exit 1/ || exit 1/" "$app/compose.yaml"
    same "the old healthcheck" "$(grep -c 'family-budget healthcheck\|GOMEM' "$app/compose.yaml")" 0
    compose up -d >/dev/null 2>&1
    people >/dev/null
    "$tmp/add-person" Annika; "$tmp/add-receipt" Annika
    others="$(owned)"
    mkdir -p "$app/db-backups" "$app/.update.lock"
    echo 999999 > "$app/.update.lock/pid"
    echo old | gzip > "$app/db-backups/budget-20260101-000000.sqlite.gz"
    update
    same "no news: exit code" "$code" 0
    says "Up to date"
    publish python-two backend
    update
    same "a new Python version: exit code" "$code" 0
    says "Update complete, backend healthy"
    backend_is python-two
    same "people" "$(people)" "Annika"
    # README_DOCKER.md, "The backend image is Go": the healthcheck not changed yet
    name_image backend-go
    timeout=40 update
    same "Go with the old healthcheck: exit code" "$code" 0
    says "doesn't fit it"
    backend_is go
    same "people" "$(people)" "Annika"
    publish go-rename backend-go
    timeout=40 update
    same "a broken Go with the old healthcheck: exit code" "$code" 1
    backend_is go
    same "people" "$(people)" "Annika"
    untouched
}

nothing_new() {
    local before which
    for which in "python backend" "go backend-go"; do
        # shellcheck disable=SC2086  # words, split on purpose
        start $which
        before=$(restarts)
        update
        same "exit code" "$code" 0
        says "Up to date"
        update
        same "exit code the second time" "$code" 0
        same "no restart" "$(restarts)" "$before"
        same "one backup, as nothing changed in between" "$(backups)" 1
        same "people" "$(people)" "Annika"
        untouched
    done
}

old_backups() { # the newest 5 and all of the last 7 days stay; what rollbacks have kept is never deleted
    local n
    start python backend
    mkdir -p "$app/db-backups/undone-files-20260101-000000"
    echo "kept" > "$app/db-backups/undone-files-20260101-000000/a-receipt"
    echo old | gzip > "$app/db-backups/undone-20260101-000000.sqlite.gz"
    for n in 1 2 3 4 5 6 7 8; do
        echo old | gzip > "$app/db-backups/budget-2026010$n-000000.sqlite.gz"
        age "$((20 - n)) days" "$app/db-backups/budget-2026010$n-000000.sqlite.gz"
    done
    age "30 days" "$app/db-backups/undone-20260101-000000.sqlite.gz" "$app/db-backups/undone-files-20260101-000000/a-receipt" \
        "$app/db-backups/undone-files-20260101-000000"
    mkdir "$app"/db-backups/{budget-20260101-000000.files,budget-20260108-000000.files,undone-before-20260101-000000,kept-files-20260101-000000,before-go-files}
    update
    same "exit code" "$code" 0
    same "5 backups" "$(backups)" 5
    same "the oldest of them" "$(find "$app/db-backups" -name 'budget-2026010*' | sort | head -n 1 | sed 's|.*/||')" budget-20260105-000000.sqlite.gz
    same "a rollback's database copy stays" "$(find "$app/db-backups" -name 'undone-20260101-000000.sqlite.gz' | wc -l)" 1
    same "and its receipt files" "$(cat "$app/db-backups/undone-files-20260101-000000/a-receipt")" kept
    same "a snapshot goes with its backup, the others stay" \
        "$(cd "$app/db-backups" && echo budget-*.files undone-before-* kept-files-* before-go-files)" \
        "budget-20260108-000000.files undone-before-20260101-000000 kept-files-20260101-000000 before-go-files"
    same "root only" "$(stat -c %a "$app/db-backups" "$app/logs" | paste -sd ' ')" "700 700"
}

cut_off_once() { # a busy NAS: the first copy comes without its end, the next one is whole
    local fault
    for fault in cut-backup-once cut-second-backup-once; do
        start python backend
        name_image backend-go
        update "$fault"
        same "exit code" "$code" 0
        same "tried again once" "$(grep -c "trying again" "$tmp/output")" 1
        backend_is go
        same "one whole backup" "$(people_in "$(find "$app/db-backups" -name '*.gz')")" "Annika"
        same "people" "$(people)" "Annika"
        untouched
    done
}

cut_off_backup() {
    local before
    start python backend
    name_image backend-go
    before=$(restarts)
    update cut-backup
    same "exit code" "$code" 1
    same "tried again twice" "$(grep -c "trying again" "$tmp/output")" 2
    says "database backup failed, not updating"
    backend_is python
    same "never stopped" "$(restarts)" "$before"
    same "nothing that looks like a backup" "$(backups)" 0
    same "no partial one either" "$(partials)" 0
    same "people" "$(people)" "Annika"
    untouched
}

cut_off_second_backup() { # the one from the stopped backend
    start python backend
    name_image backend-go
    update cut-second-backup
    same "exit code" "$code" 1
    same "tried again twice" "$(grep -c "trying again" "$tmp/output")" 2
    says "started again"
    backend_is python
    same "the first backup is kept" "$(backups)" 1
    same "people" "$(people)" "Annika"
    untouched
}

wrong_backup() { # whole by its size, but another app's database, or with a damaged page
    local fault
    for fault in foreign-backup damaged-backup; do
        start python backend
        name_image backend-go
        update "$fault"
        same "$fault: exit code" "$code" 1
        says "database backup failed, not updating"
        backend_is python
        same "nothing that looks like a backup" "$(backups)" 0
    done
    start go backend-go
    publish go-rename backend-go
    update damaged-backup
    same "from the Go image: exit code" "$code" 1
    says "database backup failed, not updating"
    same "nothing that looks like a backup" "$(backups)" 0
}

failed_restore() {
    local backup
    start python backend
    publish go-rename backend-go
    name_image backend-go
    update restore-fails
    same "exit code" "$code" 1
    says "THE ROLLBACK FAILED TOO"
    backup=$(find "$app/db-backups" -maxdepth 1 -name 'budget-*.gz')
    says "$backup"
    says "$(find "$app/db-backups" -maxdepth 1 -name 'undone-files-*')"
    both_copied
    says "$(the_snapshot 'undone-before-*')"
    same "the backend is stopped" "$(container backend '{{.State.Running}}')" false
    same "only the file that says so is left" "$(cd "$app/db-backups" && echo *.txt)" UNDO-FAILED.txt
    update
    same "the next night: exit code" "$code" 1
    says "an earlier update couldn't be undone"
    says "$backup"
    same "the next night: still stopped" "$(container backend '{{.State.Running}}')" false
    follow_the_readme_after_a_failed_rollback
    backend_is python
    same "put back by hand: people" "$(people)" "Annika"
    untouched
}

# README_DOCKER.md, "If the log says THE ROLLBACK FAILED TOO": its commands, with what the script's message names
follow_the_readme_after_a_failed_rollback() {
    local commands backup id name
    commands=$(readme_commands '#### If the log says `THE ROLLBACK FAILED TOO`')
    same "the README has the commands" "$(grep -c 'docker tag ID_FROM_THE_MESSAGE IMAGE_NAME_IN_COMPOSE_YAML' <<<"$commands")" 1
    backup=$(sed -n 's/.*backup from just before the update: \([^ ]*\)\.sqlite\.gz.*/\1/p' "$tmp/output" | tail -n 1)
    # Each image the message names: "backend <id> (as <name>)"
    while read -r id name; do
        follow "$(grep 'docker tag ID_FROM' <<<"$commands")" "ID_FROM_THE_MESSAGE=$id" "IMAGE_NAME_IN_COMPOSE_YAML=$name"
    done < <(grep -o '\(backend\|frontend\) sha256:[0-9a-f]* (as [^)]*)' "$tmp/output" | sort -u | awk '{ sub(/\)$/, "", $4); print $2, $4 }')
    follow "$(grep -v 'docker tag ID_FROM' <<<"$commands")" "BACKUP_FROM_THE_MESSAGE=${backup##*/}"
}

gave_up_before_the_old_version_started() { # the new version's container is still there: only "up -d" replaces it
    start python backend
    publish go-rename backend-go
    name_image backend-go
    update restore-fails
    same "exit code" "$code" 1
    says "THE ROLLBACK FAILED TOO"
    same "the new version's container is still there" "$(container backend '{{.Image}}')" "$(image_id "$run/go-rename")"
    follow_the_readme_after_a_failed_rollback
    backend_is python
    same "people" "$(people)" "Annika"
    same "no update is open" "$(find "$app/db-backups" -maxdepth 1 -name 'U*.txt' | wc -l)" 0
    untouched
}

wrong_compose() { # a slip in compose.yaml: the new backend would make an empty database beside the receipts and sweep them
    local slip before what
    for slip in 's|data/budget.db|data/buget.db|' 's|- GOMEMLIMIT=64MiB|- ATTACHMENTS_DIR=./data/other|' 's|./data:/app/data|./dta:/app/data|'; do
        for what in "a new image" "--force" "a new frontend" "a stopped backend" "a crashing backend"; do
            if [ "$what" = "a crashing backend" ]; then
                start go backend-go
                publish go-crash backend-go
                compose up -d >/dev/null 2>&1
                publish go backend-go
            else
                start python backend
            fi
            age "3 hours" "$app/data/attachments/Annika-receipt" "$app/data/attachments/inbox/Annika-mail"
            others="$(owned)"
            sed -i "$slip" "$app/compose.yaml"
            case "$what" in
                "a new image") name_image backend-go ;;
                "a new frontend") publish frontend-two frontend ;;
                "a stopped backend") name_image backend-go; docker stop "$run-backend" >/dev/null ;;
            esac
            before=$(container backend '{{.Id}}')
            if [ "$what" = --force ]; then update "" --force; else update; fi
            same "$slip, $what: exit code" "$code" 1
            says "names other data"
            same "the backend's container is the same" "$(container backend '{{.Id}}')" "$before"
            untouched
        done
    done
}

first_installation() { # no container and no database: nothing to compare with
    set_up go backend-go
    update
    same "exit code" "$code" 0
    says "No database to back up yet"
    same "the app answers" "$(people)" ""
    # Containers gone and a slip in compose.yaml: receipts without their database
    set_up python backend
    mkdir -p "$app/data/attachments"
    echo "a receipt" > "$app/data/attachments/a-receipt"
    age "3 hours" "$app/data/attachments/a-receipt"
    sed -i 's|data/budget.db|data/buget.db|' "$app/compose.yaml"
    update
    same "receipts without a database: exit code" "$code" 1
    says "there are receipt files but no database"
    same "nothing is started" "$(docker ps -aq --filter "label=com.docker.compose.project=$run" | wc -l)" 0
    same "the receipt is there" "$(receipt a-receipt)" "a receipt"
}

compose_changed_after_a_cut() { # the slip comes between the power cut and the next run
    local at
    # Before the new version was made: the old containers are started as they are
    start python backend
    name_image backend-go
    update "cut 1 compose up"
    sed -i 's|data/budget.db|data/buget.db|' "$app/compose.yaml"
    update
    same "exit code" "$code" 1
    says "names other data"
    backend_is python
    same "people" "$(people)" "Annika"
    untouched
    # In the undo: the database is not put back through such a file
    start python backend
    publish go-rename backend-go
    name_image backend-go
    update "cut 1 docker tag sha256.*latest"
    sed -i 's|data/budget.db|data/buget.db|' "$app/compose.yaml"
    update
    same "in the undo: exit code" "$code" 1
    says "THE UNDO STOPPED"
    says "names other data"
    same "the database is not changed" "$(people_stored)" "Kaputt"
    sed -i 's|data/buget.db|data/budget.db|' "$app/compose.yaml"
    update
    same "put right: exit code" "$code" 1
    says "rolled back to the previous version, which is healthy"
    same "people" "$(people)" "Annika"
    untouched
    nothing_left
}

deleted_by_the_new_version() { # a booked receipt, the waiting mails with their folder, a changed file: all come back
    local before snapshot
    start python backend
    echo "as it was" > "$app/data/attachments/changed"
    chmod 640 "$app/data/attachments/inbox/Annika-mail"
    chmod 750 "$app/data/attachments/inbox"
    mkdir "$app/data/attachments/inbox/@eaDir"
    echo "the NAS's own" > "$app/data/attachments/inbox/@eaDir/thumb"
    others="$(owned)"
    before=$(listing "$app/data/attachments")
    publish go-delete backend-go
    name_image backend-go
    update
    same "exit code" "$code" 1
    says "rolled back to the previous version, which is healthy"
    says "Put back"
    same "every receipt file and folder as before" "$(listing "$app/data/attachments")" "$before"
    untouched
    same "the snapshot is kept under a name of its own" "$(snapshots 'undone-before-*')" 1
    snapshot=$(the_snapshot 'undone-before-*')
    says "$snapshot"
    same "with what was there before" "$(listing "$snapshot")" "$before"
    same "what the new version had written is copied away" "$(cat "$app"/db-backups/undone-files-*/changed)" "written by the new version"
    same "the NAS's folders are not copied" "$(find "$app"/db-backups/undone-files-* -name thumb | wc -l)" 0
}

links_in_the_receipts_folder() { # the script runs as root on the NAS, and the app may write there: it follows none
    local before how
    # "no-ln": no hard link can be made, so files come back by a copy beside them
    for how in "" no-ln root; do
        start python backend
        echo "as it was" > "$app/data/attachments/changed"
        before=$(listing "$app/data/attachments")
        outside
        publish go-link backend-go
        name_image backend-go
        if [ "$how" = root ]; then
            as_root=yes in_busybox 'night "$1" 1 "$2"'
            docker run --rm -v "$app:/app" --entrypoint chown "$run/script" -R "$(id -u):$(id -g)" /app/db-backups /app/logs
        else
            update "$how"
        fi
        outside_is_left_alone
        says "rolled back to the previous version, which is healthy"
        rm -f "$app/data/attachments/changed.partial"
        same "${how:-as usual}: every receipt file and folder as before" "$(listing "$app/data/attachments")" "$before"
        same "no link is left in their places" "$(find "$app/data/attachments" -type l | wc -l)" 0
        untouched
    done
    # Links that were there before the update stay links, also in the snapshot; nothing behind them is copied
    start python backend
    outside
    ln -s ../../outside-file "$app/data/attachments/link-to-a-file"
    ln -s ../../outside-folder "$app/data/attachments/link-to-a-folder"
    name_image backend-go
    update
    outside_is_left_alone
    same "an update with them: exit code" "$code" 0
    same "they are links in the snapshot" "$(find "$(the_snapshot 'budget-*.files')" -type l | wc -l)" 2
    untouched
}

the_receipts_folder_is_a_link() { # then nothing is copied, put back or changed there
    start python backend
    outside
    publish go-linkfolder backend-go
    name_image backend-go
    update
    outside_is_left_alone
    same "exit code" "$code" 1
    says "THE UNDO STOPPED: the receipt folder is reached through a link"
    same "the database is not changed" "$(people_stored)" "Kaputt"
    command rm "$app/data/attachments"
    command mv "$app/data/attachments-away" "$app/data/attachments"
    update
    says "rolled back to the previous version, which is healthy"
    untouched
    # Already before an update: nothing is updated
    start python backend
    outside
    command mv "$app/data/attachments" "$app/data/attachments-away"
    ln -s attachments-away "$app/data/attachments"
    name_image backend-go
    update
    outside_is_left_alone
    same "a link before the update: exit code" "$code" 1
    says "the receipt folder is reached through a link"
    says "not updating"
    backend_is python
    same "no snapshot" "$(snapshots)" 0
}

unbooked_receipt_and_the_sweep() { # uploaded before the backup, deleted by the old version's sweep after the undo
    start python backend
    publish go-rename backend-go
    name_image backend-go
    cat > "$tmp/late-write" <<EOF
#!/usr/bin/env bash
echo "uploaded, not booked yet" > "$app/data/attachments/unbooked"
python3 -I -c '
import sqlite3, sys
db = sqlite3.connect(sys.argv[1], timeout=20)
db.execute("INSERT INTO attachments (id, filename, content_type, size, sha256, created_at) VALUES (?, ?, ?, ?, ?, ?)",
           ("unbooked", "beleg.jpg", "image/jpeg", 1, "u", "2026-01-01 00:00:00.000000"))
db.commit()
' "$app/data/budget.db"
EOF
    update late-write
    same "exit code" "$code" 1
    same "the old version's sweep has deleted it" "$(receipt unbooked)" "(gone)"
    same "the snapshot still has it" "$(cat "$(the_snapshot 'undone-before-*')/unbooked")" "uploaded, not booked yet"
    printf '#!/usr/bin/env bash\n"%s/add-person" Late && exec "%s/add-receipt" Late\n' "$tmp" "$tmp" > "$tmp/late-write"
}

power_cut_around_the_snapshot() { # while it is made, before it has its name, while files are put back
    local at before
    for at in "1 cp -al " "1 mv .*\.files\.partial"; do
        start python backend
        name_image backend-go
        update "cut $at"
        same "cut at \"$at\": exit code" "$code" 137
        same "no snapshot that looks finished" "$(snapshots)" 0
        update
        same "the next night: exit code" "$code" 0
        backend_is go
        same "one snapshot" "$(snapshots)" 1
        same "nothing partial is left" "$(partials)" 0
        untouched
    done
    for at in "1 ln -f " "2 ln -f "; do
        start python backend
        before=$(listing "$app/data/attachments")
        publish go-delete backend-go
        name_image backend-go
        update "cut $at"
        same "cut at \"$at\": exit code" "$code" 137
        same "the database is not changed yet" "$(people_stored)" "Kaputt"
        update
        same "the next night: exit code" "$code" 1
        says "rolled back to the previous version, which is healthy"
        same "every receipt file and folder as before" "$(listing "$app/data/attachments")" "$before"
        same "people" "$(people)" "Annika"
        nothing_left
    done
}

snapshot_without_links() { # a copy where there are no hard links; neither: nothing is updated
    local snapshot
    start python backend
    name_image backend-go
    update no-links
    same "exit code" "$code" 0
    snapshot=$(the_snapshot 'budget-*.files')
    same "a copy" "$(listing "$snapshot")" "$(listing "$app/data/attachments")"
    same "not a link" "$([ "$snapshot/Annika-receipt" -ef "$app/data/attachments/Annika-receipt" ] || echo yes)" yes
    start python backend
    name_image backend-go
    echo "no-snapshot" > "$tmp/fault"
    # Both refused
    sed -i 's/^    no-links:"cp -al "\*)/    no-links:"cp -al "*|no-snapshot:"cp -al "*)/' "$bin/cp"
    update no-snapshot
    same "neither: exit code" "$code" 1
    says "not updating"
    says "the app was stopped and is started again"
    backend_is python
    same "no snapshot, no partial one" "$(snapshots) $(partials)" "0 0"
    same "people" "$(people)" "Annika"
    untouched
}

snapshot_gone() { # without it the undo can't tell what to bring back: it stops
    start python backend
    publish go-rename backend-go
    name_image backend-go
    update "cut 1 compose restart"
    command rm -rf "$app"/db-backups/budget-*.files
    update
    same "exit code" "$code" 1
    says "THE UNDO STOPPED: the snapshot of the receipts"
    same "the database is not changed" "$(people_stored)" "Kaputt"
}

missing_after_a_healthy_update() { # a new version that deletes receipts and is healthy: a few are told, many make a mail
    start python backend
    more_receipts 8
    publish go-tidy backend-go
    name_image backend-go
    update
    same "one deleted: exit code" "$code" 0
    says "1 receipt files from before the update are gone"
    start python backend
    more_receipts 8
    publish go-purge backend-go
    name_image backend-go
    update
    same "eight deleted: exit code" "$code" 1
    says "8 receipt files from before the update are gone"
    same "the new version runs" "$(container backend '{{.Image}}')" "$(image_id "$run/go-purge")"
    same "the snapshot is kept for good" "$(cat "$(the_snapshot 'kept-files-*')/old-8")" "old receipt 8"
    says "$(the_snapshot 'kept-files-*')"
    nothing_left
}

docker_goes_away() { # as when the NAS restarts Docker: nothing is claimed, and the next run finishes it
    start python backend
    name_image backend-go
    update "gone-after compose restart frontend"
    same "exit code" "$code" 1
    says "Docker doesn't answer"
    same "doesn't give up" "$(find "$app/db-backups" -name 'UNDO-FAILED.txt' | wc -l)" 0
    same "nor claims that the backend is stopped" "$(grep -c 'backend is stopped\|ROLLBACK FAILED' "$tmp/output")" 0
    update
    same "the next night: exit code" "$code" 0
    says "the update had succeeded"
    backend_is go
    same "people" "$(people)" "Annika"
    untouched
    nothing_left
    # In the undo
    local at
    for at in "compose stop backend" "compose run .*family-budget restore"; do
        start python backend
        publish go-rename backend-go
        name_image backend-go
        update "gone-at $at"
        same "gone at \"$at\": exit code" "$code" 1
        says "Docker doesn't answer"
        same "doesn't give up" "$(find "$app/db-backups" -name 'UNDO-FAILED.txt' | wc -l)" 0
        update
        same "the next night: exit code" "$code" 1
        says "rolled back to the previous version, which is healthy"
        same "people" "$(people)" "Annika"
        untouched
        nothing_left
    done
}

started_by_hand() { # after the script had stopped it: a healthy one is never restored over
    local how
    for how in running "stopped again"; do
        start python backend
        publish go-rename backend-go
        name_image backend-go
        update "cut 1 docker tag sha256.*latest"
        publish python backend-go    # at the tag it was cut just before it
        compose up -d >/dev/null 2>&1
        compose restart frontend >/dev/null 2>&1
        same "$how: started by hand" "$(people)" "Kaputt"
        "$tmp/add-person" Later
        [ "$how" = running ] || docker stop "$run-backend" >/dev/null
        update
        same "the next night: exit code" "$code" 1
        says "was started since then and is healthy"
        says "Nothing is restored"
        says "the version from before"
        says "$(find "$app/db-backups" -maxdepth 1 -name 'budget-*.gz')"
        says "The receipt files as they were before the update: $(the_snapshot 'undone-before-*')"
        same "what was entered stays" "$(people)" "Kaputt Later"
        nothing_left
    done
    # The backend works but the frontend doesn't lead to it: nothing is restored either
    start python backend
    publish go-rename backend-go
    name_image backend-go
    publish frontend-two frontend    # a new one in the same update
    update "cut 1 docker tag sha256.*latest"
    publish python backend-go
    compose up -d >/dev/null 2>&1
    "$tmp/add-person" Later
    docker rm -f "$run-frontend" >/dev/null
    update
    same "no frontend: exit code" "$code" 1
    says "the backend works, the frontend doesn't"
    same "the frontend's name is the old one's again, for the command in the message" \
        "$(image_id "$run/frontend:latest")" "$(image_id "$run/frontend-one")"
    same "what was entered stays" "$(people_stored)" "Kaputt Later"
    same "the update stays open" "$(find "$app/db-backups" -maxdepth 1 -name 'UPDATE-UNDOING.txt' | wc -l)" 1
    compose up -d --no-deps frontend >/dev/null 2>&1
    update
    says "was started since then and is healthy"
    same "people" "$(people)" "Kaputt Later"
    nothing_left
}

same_second_copies() { # two undos' copies with one stamp: neither goes over the other
    start python backend
    publish go-rename backend-go
    name_image backend-go
    update same-second
    publish go-rename backend-go
    command rm "$app/data/attachments/go-new" "$app/data/attachments/inbox/go-mail"    # taken in anew
    update same-second --force
    same "two copies of the database" "$(find "$app/db-backups" -maxdepth 1 -name 'undone-20260101-101010*.gz' | wc -l)" 2
    same "two folders of receipt files" "$(find "$app/db-backups" -maxdepth 1 -name 'undone-files-20260101-101010*' | wc -l)" 2
}

nas_folder_in_the_copy() {
    start python backend
    publish go-rename backend-go
    name_image backend-go
    update eadir
    same "exit code" "$code" 1
    says "rolled back to the previous version, which is healthy"
}

receipts_cannot_be_copied() { # then the database must not be touched; the next run, with the cause gone, finishes it
    local fault
    for fault in cp-fails cp-short; do
        start python backend
        publish go-rename backend-go
        name_image backend-go
        update "$fault"
        same "$fault: exit code" "$code" 1
        says "THE UNDO STOPPED: the receipt files"
        says "run nas-update.sh again"
        same "the database is not changed" "$(people_stored)" "Kaputt"
        same "the backend is stopped" "$(container backend '{{.State.Running}}')" false
        same "no folder that looks finished" "$(folders)" 0
        same "and no partial one left" "$(partials)" 0
        update "$fault"
        same "still so the next night: exit code" "$code" 1
        same "the database is still not changed" "$(people_stored)" "Kaputt"
        update
        same "the cause gone: exit code" "$code" 1
        says "rolled back to the previous version, which is healthy"
        backend_is python
        same "people" "$(people)" "Annika"
        both_copied
        untouched
        nothing_left
    done
}

nas_that_keeps_no_times() { # plain cp where "cp -p" is refused: the content is what counts
    start python backend
    publish go-rename backend-go
    name_image backend-go
    update cp-p-refused
    same "exit code" "$code" 1
    says "rolled back to the previous version, which is healthy"
    both_copied
    same "the content" "$(cat "$app"/db-backups/undone-files-*/inbox/go-mail)" "a mail the new version received"
}

power_cut_and_the_sweep() { # the new version ran for hours until the next run: the old one would delete its receipts
    local backup
    start python backend
    publish go-rename backend-go
    name_image backend-go
    update "cut 1 compose restart"
    same "exit code" "$code" 137
    backup=$(find "$app/db-backups" -maxdepth 1 -name 'budget-*.gz')
    age "3 hours" "$backup"
    age "4 hours" "$app/data/attachments/Annika-receipt" "$app/data/attachments/inbox/Annika-mail"
    others="$(owned)"
    # One as if the clock had gone back: older than the backup, but not there when it was made
    echo "a receipt taken after a clock went back" > "$app/data/attachments/go-clock"
    age "1 day" "$app/data/attachments/go-clock"
    age "2 hours" "$app/data/attachments/go-new" "$app/data/attachments/inbox/go-mail"
    note_new go-new go-clock inbox/go-mail
    publish go backend-go
    update "publishes $run/go $run/backend-go:latest"
    same "the next night: exit code" "$code" 1
    says "cut off"
    backend_is python
    same "people" "$(people)" "Annika"
    same "all three are copied" "$(kept)" "go-clock go-new inbox/go-mail"
    copies_are_whole
    same "the old version has deleted them, as files without a booking" \
        "$(find "$app/data/attachments" -name 'go-*' | wc -l)" 0
    untouched
    nothing_left
}

power_cut_while_copying_receipts() { # no folder looks finished before it is, and the database waits
    local at
    for at in "1 cp -p .*go-" "2 cp -p .*go-" "1 mv .*undone-files"; do
        start python backend
        publish go-rename backend-go
        name_image backend-go
        update "cut $at"
        same "cut at \"$at\": exit code" "$code" 137
        same "the database is not changed yet" "$(people_stored)" "Kaputt"
        same "no folder that looks finished" "$(folders)" 0
        update
        same "the next night: exit code" "$code" 1
        says "rolled back to the previous version, which is healthy"
        backend_is python
        same "people" "$(people)" "Annika"
        both_copied
        same "no partial folder is left" "$(partials)" 0
        untouched
        nothing_left
    done
}

closed_terminal() { # Ctrl-C, a closed terminal and a "stop", again and again, to all of the script's process group
    start go backend-go
    publish go-rename backend-go
    (
        until grep -q "Stopping the backend" "$app/logs/update.log" 2>/dev/null; do sleep 0.1; done
        while kill -INT -- "-$(cat "$tmp/group")" && kill -HUP -- "-$(cat "$tmp/group")" && kill -TERM -- "-$(cat "$tmp/group")"; do
            sleep 0.2
        done
    ) 2>/dev/null &
    local killer=$!
    update
    wait $killer || true
    same "exit code" "$code" 1
    says "rolled back to the previous version, which is healthy"
    backend_is go
    same "people" "$(people)" "Annika"
    both_copied
    untouched
    nothing_left
}

cut_off_before_the_new_version() { # at the stop, and at the backup after it: nothing can have been changed
    local at
    for at in "docker stop" "docker run .*volumes-from.*backup -"; do
        start python backend
        name_image backend-go
        update "cut 1 $at"
        same "cut at \"$at\": exit code" "$code" 137
        # The next night has no registry: at least the app must be back
        update pull-fails
        same "without a registry: exit code" "$code" 1
        backend_is python
        same "people" "$(people)" "Annika"
        update
        same "the next night: exit code" "$code" 0
        backend_is go
        same "people" "$(people)" "Annika"
        untouched
        nothing_left
    done
}

cut_off_update() { # later, and in each step of the rollback: the next run finishes it and fails, so that a mail is sent
    local at
    # Starting, waiting for the new version, stopping it, copying its database (the second such copy of this run), the
    # old image's name, the database
    for at in "1 compose up" "1 compose restart" "1 compose stop backend" "2 docker run .*volumes-from.*backup -" \
        "1 docker tag sha256.*latest" "1 compose run .*family-budget restore"; do
        start python backend
        publish go-rename backend-go
        name_image backend-go
        update "cut $at"
        same "cut at \"$at\": exit code" "$code" 137
        # A fixed version is published by now: it must not take the changed database
        update "publishes $run/go $run/backend-go:latest"
        same "the next night: exit code" "$code" 1
        says "cut off"
        says "$(copies)"
        same "people in the copy" "$(people_in "$(copies)")" "Kaputt"
        backend_is python
        same "people, with the old name" "$(people)" "Annika"
        # Cut before the new version ever ran: it took no receipts
        [ "$at" = "1 compose up" ] || both_copied
        untouched
        nothing_left
        publish go backend-go
        update
        same "the night after: exit code" "$code" 0
        backend_is go
    done
}

cut_off_after_the_restore() { # what the family writes after that must stay
    local at
    for at in "2 compose up" "2 compose restart"; do
        start python backend
        publish go-rename backend-go
        name_image backend-go
        update "cut $at"
        same "cut at \"$at\": exit code" "$code" 137
        compose up -d >/dev/null 2>&1
        compose restart frontend >/dev/null 2>&1
        people >/dev/null
        "$tmp/add-person" Later
        update
        same "the next night: exit code" "$code" 1
        says "cut off"
        backend_is python
        same "people" "$(people)" "Annika Later"
        both_copied
        untouched
        nothing_left
    done
}

cut_off_but_healthy() { # the new version had only not been waited for
    start python backend
    name_image backend-go
    update "cut 1 compose restart"
    same "exit code" "$code" 137
    compose restart frontend >/dev/null 2>&1
    people >/dev/null
    "$tmp/add-person" Later
    update
    same "the next night: exit code" "$code" 0
    says "cut off"
    backend_is go
    same "people" "$(people)" "Annika Later"
    untouched
    nothing_left
}

cut_off_and_stopped_later() { # healthy for a day, then the NAS stops it: a day's entries must not be thrown away
    start python backend
    name_image backend-go
    update "cut 1 compose restart"
    compose restart frontend >/dev/null 2>&1
    people >/dev/null
    "$tmp/add-person" Later
    docker stop "$run-backend" "$run-frontend" >/dev/null
    update
    same "exit code" "$code" 0
    says "the update had succeeded"
    backend_is go
    same "people" "$(people)" "Annika Later"
    untouched
    nothing_left
}

cut_off_while_undoing() { # then someone starts the app by hand, and it is not healthy: the undo goes on
    local at
    for at in "1 docker tag sha256.*latest" "1 compose run .*family-budget restore"; do
        start python backend
        publish go-rename backend-go
        name_image backend-go
        update "cut $at"
        publish go-rename backend-go    # the broken one again
        compose up -d >/dev/null 2>&1
        "$tmp/add-person" Later
        update
        same "cut at \"$at\", the next night: exit code" "$code" 1
        same "the copy is on the disk before anything is overwritten" "$(synced_before_restore)" yes
        same "copies: one of each run" "$(find "$app/db-backups" -maxdepth 1 -name 'undone-*.gz' | wc -l)" 2
        says "the newest is $(copies)"
        says "everything entered since"
        backend_is python
        same "people" "$(people)" "Annika"
        same "people in the newest copy" "$(people_in "$(copies)")" "Kaputt Later"
        both_copied
        untouched
        nothing_left
    done
}

copy_of_a_damaged_database() { # no backup can be made of it: the file itself is kept
    start python backend
    publish go-wreck backend-go
    name_image backend-go
    update "cut 1 compose restart"
    docker exec "$run-backend" sh -c 'echo "the rest of a transaction" > "${DATABASE_URL#sqlite:///}-journal"'
    update "cut 1 -c cat "
    same "cut while copying: exit code" "$code" 137
    same "nothing that looks like a copy" "$(copies)" ""
    update
    same "exit code" "$code" 1
    says "rolled back to the previous version, which is healthy"
    says "$(copies)"
    same "the copy" "$(gunzip -c "$app"/db-backups/undone-*.raw.gz | sha256sum)" "$(sha256sum < "$(find "$app/data" -name 'budget.db.damaged-*')")"
    same "the copy of what belongs to it" "$(gunzip -c "$app"/db-backups/undone-*.raw-journal.gz)" "the rest of a transaction"
    same "people" "$(people)" "Annika"
}

no_copy_of_the_database() { # nothing is overwritten without it, not even minutes after the update began
    start python backend
    publish go-rename backend-go
    name_image backend-go
    update copies-cut
    same "exit code" "$code" 1
    says "THE UNDO STOPPED: the database"
    says "$(find "$app/db-backups" -maxdepth 1 -name 'budget-*.gz')" || true
    same "nothing is overwritten" "$(people_stored)" "Kaputt"
    same "nothing that looks like a copy" "$(copies)" ""
    update
    same "the next night: exit code" "$code" 1
    says "rolled back to the previous version, which is healthy"
    same "people" "$(people)" "Annika"
    both_copied
}

cut_off_frontend_update() {
    local at
    for at in "1 compose up" "1 docker exec .*wget"; do
        start go backend-go
        publish frontend-two frontend
        update "cut $at"
        update
        same "cut at \"$at\", the next night: exit code" "$code" 0
        says "the update had succeeded"
        same "it isn't installed a second time" "$(grep -c "Updating:" "$tmp/output")" 0
        frontend_is frontend-two
        same "people" "$(people)" "Annika"
        nothing_left
    done
    # Someone has put the old name back
    start go backend-go
    publish frontend-two frontend
    update "cut 1 compose up"
    docker tag "$run/frontend:previous" "$run/frontend:latest"
    update
    same "the old one by hand: exit code" "$code" 0
    says "the version from before runs and is healthy"
    nothing_left
}

marker_that_stays() {
    start python backend
    name_image backend-go
    update marker-stays
    same "exit code" "$code" 1
    says "UPDATE-STARTED.txt can't be removed"
    backend_is go
    update
    same "the next night: exit code" "$code" 0
    nothing_left
}

help_text() {
    bash "$script" --help > "$tmp/output"
    same "the last line" "$(tail -n 1 "$tmp/output" | cut -c1-22)" "# See README_DOCKER.md"
}

cut_off_without_the_backup() {
    local backup
    start python backend
    publish go-rename backend-go
    name_image backend-go
    update "cut 1 compose restart"
    backup=$(find "$app/db-backups" -maxdepth 1 -name 'budget-*.gz')
    command mv "$backup" "$tmp/away.gz"
    update
    same "the next night: exit code" "$code" 1
    says "$backup"
    says "$(image_id "$run/python")"
    update
    same "the night after: exit code" "$code" 1
    says "nothing is updated"
    same "the backend is stopped" "$(container backend '{{.State.Running}}')" false
}

backend_that_does_not_stop() {
    start python backend
    publish go-rename backend-go
    name_image backend-go
    update stop-fails
    same "exit code" "$code" 1
    says "THE ROLLBACK FAILED TOO"
    says "$(the_snapshot 'budget-*.files')"
    same "doesn't say that the backend is stopped" "$(grep -c 'backend is stopped' "$tmp/output")" 0
}

in_busybox() { # <nights> <docker run option>...: runs them in a container with BusyBox's tools, as on a NAS
    local nights=$1
    shift
    docker build -q -t "$run/script" - >/dev/null <<EOF
FROM docker:$(docker version -f '{{.Server.Version}}' | cut -d. -f1,2)-cli
RUN apk add -q bash
EOF
    printf '%s\n' 'night() { HEALTH_TIMEOUT=20 bash "$1/nas-update.sh"; echo "night $2: exit code $?, $(docker inspect -f '\''{{.Id}} {{.State.StartedAt}} {{.RestartCount}}'\'' "$3")"; }' "$nights" > "$tmp/nights"
    : > "$tmp/calls"
    local as=(--user "$(id -u):$(id -g)" --group-add "$(stat -c %g /var/run/docker.sock)")
    [ -z "${as_root:-}" ] || as=()
    docker run --rm --name "$run-script" "${as[@]}" \
        -e HOME=/tmp -v /var/run/docker.sock:/var/run/docker.sock -v "$tmp:$tmp" \
        -e "PATH=$tmp/bin-in-container:/usr/local/bin:/usr/bin:/bin" "$@" \
        --entrypoint bash "$run/script" "$tmp/nights" "$app" "$run-backend" "$tmp" </dev/null >"$tmp/output" 2>&1 || true
    : > "$tmp/fault"
}

busybox_tools() { # the undo and the way there with the tools a NAS has
    start python backend
    publish go-rename backend-go
    name_image backend-go
    in_busybox 'night "$1" 1 "$2"; night "$1" 2 "$2"'
    says "rolled back to the previous version, which is healthy"
    says "night 1: exit code 1"
    says "night 2: exit code 0"    # the stand-in pulls nothing: the broken image doesn't come again
    backend_is python
    same "people" "$(people)" "Annika"
    both_copied
    note_new go-new inbox/go-mail
    copies_are_whole
    untouched
}

busybox_as_root() { # as on the NAS: the folders that come back are the app's user's, not root's
    local before
    start python backend
    before=$(listing "$app/data/attachments")
    publish go-delete backend-go
    name_image backend-go
    as_root=yes in_busybox 'night "$1" 1 "$2"'
    # What root has made, for this test to read
    docker run --rm -v "$app:/app" --entrypoint chown "$run/script" -R "$(id -u):$(id -g)" /app/db-backups /app/logs
    says "rolled back to the previous version, which is healthy"
    same "every receipt file and folder as before, inbox/ too" "$(listing "$app/data/attachments")" "$before"
    same "people" "$(people)" "Annika"
}

full_disk() { # db-backups and logs are disks of 128 KB, in a container, as only root may mount them here
    local before
    local disks=(--tmpfs "$app/db-backups:size=128k,uid=$(id -u),mode=700" --tmpfs "$app/logs:size=128k,uid=$(id -u),mode=700")
    start go backend-go
    publish go-rename backend-go
    mkdir -p "$app/db-backups" "$app/logs"
    before=$(restarts)
    in_busybox 'head -c 1000000 /dev/zero > "$1/db-backups/filler"; night "$1" 1 "$2"; rm "$1/db-backups/filler"
        echo disk-fills > "$3/fault"; night "$1" 2 "$2"; night "$1" 3 "$2"' "${disks[@]}"
    says "night 1: exit code 1, $before"
    says "night 2: exit code 1"
    says "THE ROLLBACK FAILED TOO"
    same "the backup's name, each time it is told" "$(grep -c "The backup from just before the update: $app/db-backups/budget-.*gz" "$tmp/output")" 2
    says "night 3: exit code 1"
    says "nothing is updated"
    # No room for the receipt files: nothing is overwritten
    start go backend-go
    publish go-big backend-go
    mkdir -p "$app/db-backups" "$app/logs"
    in_busybox 'night "$1" 1 "$2"; ls -A "$1/db-backups"' "${disks[@]}"
    says "THE UNDO STOPPED: the receipt files"
    same "the database is not changed" "$(people_stored)" "Kaputt"
    same "no folder that looks finished, and no partial one" "$(grep -c '^\(\.\)\?undone-files' "$tmp/output")" 0
    same "the backend is stopped" "$(container backend '{{.State.Running}}')" false
}

broken_frontend() {
    local before
    start python backend
    name_image backend-go
    publish frontend-broken frontend
    update
    same "both new: exit code" "$code" 1
    says "rolled back to the previous version, which is healthy"
    backend_is python
    frontend_is frontend-one
    same "people" "$(people)" "Annika"
    start go backend-go
    before=$(restarts)
    publish frontend-broken frontend
    update
    same "only the frontend new: exit code" "$code" 1
    says "rolled back to the previous version, which is healthy"
    frontend_is frontend-one
    same "the backend isn't restarted" "$(restarts)" "$before"
    same "people" "$(people)" "Annika"
    untouched
    nothing_left
}

app_down_and_no_update() { # no registry, or no backup: the app is started again all the same
    local fault
    for fault in pull-fails cut-second-backup; do
        start python backend
        docker stop "$run-backend" "$run-frontend" >/dev/null
        update "$fault"
        same "$fault: exit code" "$code" 1
        says "started again"
        backend_is python
        same "people" "$(people)" "Annika"
    done
}

no_containers() { # after "docker compose down": the database is backed up all the same
    start python backend
    remove_containers
    name_image backend-go
    update
    same "exit code" "$code" 0
    same "a backup" "$(backups)" 1
    same "with the family in it" "$(people_in "$(find "$app/db-backups" -name 'budget-*.gz')")" Annika
    backend_is go
    same "people" "$(people)" "Annika"
    untouched
}

image_not_there() { # a name no pull brought (a package that isn't public): nothing is stopped
    local before
    start python backend
    before=$(restarts)
    name_image backend-nowhere
    update
    same "exit code" "$code" 1
    says "backend-nowhere:latest isn't there"
    same "never stopped" "$(restarts)" "$before"
    same "people" "$(people)" "Annika"
}

compose_file_with_a_mistake_after_a_cut() { # the app that was stopped runs again all the same
    start python backend
    name_image backend-go
    update "cut 1 docker stop"
    docker stop "$run-backend" "$run-frontend" >/dev/null
    sed -i 's/^    restart: unless-stopped/   restart unless-stopped/' "$app/compose.yaml"
    update
    same "exit code" "$code" 1
    says "compose.yaml"
    same "the app runs" "$(people)" "Annika"
}

compose_file_with_a_mistake() {
    local before
    start python backend
    before=$(restarts)
    sed -i 's/^    restart: unless-stopped/   restart unless-stopped/' "$app/compose.yaml"
    update pull-fails    # as "compose pull" does then
    same "exit code" "$code" 1
    says "compose.yaml"
    same "doesn't blame the pull" "$(grep -c "pull failed" "$tmp/output")" 0
    same "no restart" "$(restarts)" "$before"
}

two_at_once() {
    start python backend
    name_image backend-go
    (
        until grep -q "Stopping the backend" "$app/logs/update.log" 2>/dev/null; do sleep 0.1; done
        code=0
        PATH="$bin:$PATH" setsid -w bash "$app/nas-update.sh" </dev/null >"$tmp/second" 2>&1 || code=$?
        echo "exit code $code" >> "$tmp/second"
    ) &
    local second=$!
    update
    wait $second
    same "the first: exit code" "$code" 0
    same "the second is turned away" "$(grep -c "Another update is running\|exit code 1" "$tmp/second")" 2
    backend_is go
    same "people" "$(people)" "Annika"
}

stale_lock() {
    start python backend
    # As today's script left it, empty after a power cut; then the pid of another program, as a link
    mkdir "$app/.update.lock"
    : > "$app/.update.lock/pid"
    update
    same "an empty one: exit code" "$code" 0
    ln -sfn 1 "$app/.update.lock"
    update
    same "another program's: exit code" "$code" 0
    says "Taking over the lock"
    # Today's script is still running
    mkdir "$app/.update.lock" "$tmp/older"
    echo 'sleep 60; exit' > "$tmp/older/nas-update.sh"
    bash "$tmp/older/nas-update.sh" &
    local older=$!
    echo $older > "$app/.update.lock/pid"
    update
    same "an older script's that runs: exit code" "$code" 1
    says "Another update is running"
    same "its lock is still there" "$(cat "$app/.update.lock/pid")" "$older"
    kill $older
    wait $older 2>/dev/null || true
    update
    same "an older script's that ended: exit code" "$code" 0
    same "no lock is left" "$(find "$app" -maxdepth 1 -name '.update.lock*' | wc -l)" 0
}

only_the_frontend() {
    local before
    start go backend-go
    before=$(restarts)
    publish frontend-two frontend
    update
    same "exit code" "$code" 0
    frontend_is frontend-two
    same "the backend isn't restarted" "$(restarts)" "$before"
    same "people" "$(people)" "Annika"
    untouched
}

wanted_images() { # as recorded from both composes, shortened; "backend" is also the name of a network here, and a
    # dependency with an image-like line
    local v1 v2
    v1="services:
  backend:
    environment:
      DATABASE_URL: sqlite:///./data/budget.db
      image: wrong
    healthcheck:
      test:
      - CMD-SHELL
      - family-budget healthcheck 2>/dev/null || python3 -c 'import urllib.request; urllib.request.urlopen(\"http://localhost:8000/health\")'
        2>/dev/null || exit 1
    image: ghcr.io/frankandreas/family-budget-dashboard/backend-go:latest
    user: 999:999
  frontend:
    depends_on:
      backend:
        condition: service_started
    image: 'ghcr.io/frankandreas/family-budget-dashboard/frontend:latest'
    ports:
    - published: 8081
      target: 8080
version: '3.9'
"
    v2="name: family-budget
services:
  backend:
    environment:
      DATABASE_URL: sqlite:///./data/budget.db
      image: wrong
    image: ghcr.io/frankandreas/family-budget-dashboard/backend-go:latest
    networks:
      default: null
    volumes:
      - type: bind
        source: /volume1/docker/family-budget/data
        target: /app/data
        bind:
          create_host_path: true
  frontend:
    depends_on:
      backend:
        condition: service_started
        required: true
    image: \"ghcr.io/frankandreas/family-budget-dashboard/frontend:latest\"
networks:
  backend:
    image: wrong
  default:
    name: family-budget_default"
    (
        # shellcheck disable=SC2034  # used by the function
        LOG_FILE=/dev/null
        eval "$(sed -n -e '/^wanted_image() {/,/^}/p' -e '/^previous_name() {/,/^}/p' "$script")"
        for config in "$v1" "$v2"; do
            compose() { printf '%s\n' "$config"; }
            wanted_image backend
            wanted_image frontend
        done
        previous_name localhost:5000/family-budget-dashboard/backend
        previous_name localhost:5000/family-budget-dashboard/backend:latest
    ) > "$tmp/output" 2>&1 || true
    same "the images" "$(paste -sd ' ' "$tmp/output")" "$(echo \
        ghcr.io/frankandreas/family-budget-dashboard/backend-go:latest ghcr.io/frankandreas/family-budget-dashboard/frontend:latest \
        ghcr.io/frankandreas/family-budget-dashboard/backend-go:latest ghcr.io/frankandreas/family-budget-dashboard/frontend:latest \
        localhost:5000/family-budget-dashboard/backend:previous localhost:5000/family-budget-dashboard/backend:previous)"
}

all="help_text wanted_images python_to_go python_to_broken_go python_to_wrecking_go go_to_python crashing_go_to_python
    go_to_broken_go first_run_on_the_nas nothing_new old_backups cut_off_backup cut_off_second_backup wrong_backup
    failed_restore receipts_cannot_be_copied nas_that_keeps_no_times power_cut_and_the_sweep
    power_cut_while_copying_receipts closed_terminal cut_off_before_the_new_version cut_off_update
    cut_off_after_the_restore cut_off_but_healthy cut_off_without_the_backup cut_off_and_stopped_later
    cut_off_while_undoing copy_of_a_damaged_database no_copy_of_the_database cut_off_frontend_update marker_that_stays
    backend_that_does_not_stop busybox_tools full_disk broken_frontend app_down_and_no_update no_containers
    image_not_there compose_file_with_a_mistake two_at_once stale_lock only_the_frontend gave_up_before_the_old_version_started
    wrong_compose first_installation compose_changed_after_a_cut deleted_by_the_new_version
    unbooked_receipt_and_the_sweep power_cut_around_the_snapshot snapshot_without_links snapshot_gone
    missing_after_a_healthy_update docker_goes_away started_by_hand same_second_copies nas_folder_in_the_copy
    compose_file_with_a_mistake_after_a_cut busybox_as_root links_in_the_receipts_folder the_receipts_folder_is_a_link
    frontend_breaks_after_a_cut old_used_after_a_cut up_fails_after_a_cut used_then_backend_broke
    used_then_restart_fails odd_file_names
    backend_ends_during_the_backup cut_off_once"
# shellcheck disable=SC2046  # names, split on purpose
[ $# -gt 0 ] || set -- $(tr -s ' \n' '\n' <<<"$all" | awk -v part="${PART:-1/1}" 'BEGIN { split(part, p, "/") } NR % p[2] == p[1] % p[2]')
for name in "$@"; do
    echo "== $name"
    case_failed=0
    "$name"
    if [ "$case_failed" = 1 ]; then
        sed 's/^/   | /' "$tmp/output" | cut -c1-400
        [ ! -f "$app/logs/update.log" ] || { echo "   --- update.log"; tail -n 25 "$app/logs/update.log" | sed 's/^/   | /' | cut -c1-300; }
    fi
done
if [ "$failed" = 0 ]; then echo "nas-update ok: $# cases"; else echo "nas-update: $failed check(s) failed" >&2; exit 1; fi
