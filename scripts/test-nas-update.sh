#!/usr/bin/env bash
# Tests scripts/nas-update.sh with real containers: the switch between the Python and the Go backend, updates that go
# wrong, power cuts, and nights without news. Each case looks at the running image, the people in the database, the
# receipt files and the exit code. All data is invented.
#   scripts/test-nas-update.sh [case...]      (default: all; the names are at the end of this file)
# PART=2/3: only the second of three parts (they can run at once, each with a PORT of its own).
# GO_IMAGE: the Go backend's image to use instead of building it (backend-go/Dockerfile); PYTHON_IMAGE: the Python one's
# instead of building it (backend/Dockerfile); NAS_UPDATE: another script to test;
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
remove_containers() { # not "compose down": a case may have left a compose file with a mistake
    local things
    things=$(docker ps -aq --filter "label=com.docker.compose.project=$run")
    # shellcheck disable=SC2086  # ids, split on purpose
    [ -z "$things" ] || docker rm -f $things >/dev/null 2>&1 || true
}
cleanup() {
    local things
    trap '' INT TERM    # a second one must not leave half of it
    remove_containers
    docker network rm "${run}_default" >/dev/null 2>&1 || true
    things=$(docker images --format '{{.Repository}}:{{.Tag}}' --filter "reference=$run/*")
    # shellcheck disable=SC2086
    [ -z "$things" ] || docker rmi $things >/dev/null 2>&1 || true
    [ -z "$tmp" ] || { chmod -R u+rwX "$tmp"; rm -rf "$tmp"; }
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
take python "${PYTHON_IMAGE:-}" backend
take go "${GO_IMAGE:-}" backend-go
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
case "$1" in
    rename) take_receipts; change 's/Annika/Kaputt/g'; exec family-budget serve --port 8009 ;;
    big) head -c 400000 /dev/urandom > "$receipts/go-big"; take_receipts; change 's/Annika/Kaputt/g'; exec family-budget serve --port 8009 ;;
    wreck) take_receipts; change '$_ = "x" x length'; exec sleep 600 ;;
    crash) exit 1 ;;
esac
EOF
for how in rename big wreck crash; do
    docker build -q -t "$run/go-$how" -f - "$tmp/broken" >/dev/null <<EOF
FROM $run/go
COPY broken.sh /broken.sh
ENTRYPOINT ["sh", "/broken.sh"]
CMD ["$how"]
EOF
done

# --- the healthcheck -------------------------------------------------------------------------------------------------
# README_DOCKER.md ("Trying the Go backend") gives the compose file's line, which Andreas copies to the NAS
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
case "$fault:$called" in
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
for tool in cp mv rm sync; do
    cat > "$bin/$tool" <<'EOF'
#!/usr/bin/env bash
. "$(dirname "$0")/noted"
PATH=${PATH#*:}    # without this folder
tool=$(basename "$0")
case "$fault:$tool $*" in
    # A folder nothing can be removed from, when the update is over
    marker-stays:"rm "*UPDATE-*) echo "made to fail" >&2; exit 1 ;;
    # A receipt that can't be read, one that arrives short, and a NAS that won't carry over time and owner
    cp-fails:"cp "*attachments/*) echo "made to fail" >&2; exit 1 ;;
    cp-short:"cp "*attachments/*) command cp "$@" && truncate -s 3 "${@: -1}"; exit ;;
    cp-p-refused:"cp -p "*attachments/*) echo "made to fail" >&2; exit 1 ;;
esac
exec "$tool" "$@"
EOF
    chmod +x "$bin/$tool"
done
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
# add-person <name>: written into the database, while the backend runs
exec python3 -I -c '
import sqlite3, sys, uuid
db = sqlite3.connect(sys.argv[1], timeout=20)
db.execute("INSERT INTO users (id, username, role, is_active) VALUES (?, ?, ?, ?)", (str(uuid.uuid4()), sys.argv[2], "CHILD", 1))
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
chmod +x "$tmp/add-person" "$tmp/add-receipt" "$tmp/late-write"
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
    [ ! -e "$app/data" ] || chmod -R u+rwX "$app"
    rm -rf "${app:?}"/* "$app/.env" "$app/.update.lock" "$tmp/fault" "$tmp/calls"
    cp "$script" "$app/nas-update.sh"
    # The repository's compose file, with names, ports and a faster healthcheck of this run; the app without a hub
    sed -e "s|ghcr.io/frankandreas/family-budget-dashboard/|$run/|" -e "s|container_name: budget-|container_name: $run-|" \
        -e '/^    build:/d' -e 's/interval: 30s/interval: 2s/' "$root/docker-compose.yml" > "$app/compose.yaml"
    printf 'PUID=%s\nPGID=%s\nPORT=127.0.0.1:%s\n' "$(id -u)" "$(id -g)" "$port" > "$app/.env"
    mkdir -p "$app/data"
    echo "a file of the data folder" > "$app/data/other.txt"
    publish python backend; publish go backend-go; publish frontend-one frontend
    publish "$1" "$2"
    name_image "$2"
}
start() { # <image> <name>: the app with this backend image under this name, Annika and her receipts in it
    set_up "$1" "$2"
    compose up -d >/dev/null 2>&1
    people >/dev/null
    { "$tmp/add-person" Annika && "$tmp/add-receipt" Annika; } || { docker logs --tail 40 "$run-backend" >&2; exit 1; }
    others="$(owned)"
}
owned() { # what no update may touch: the data folder's other files and Annika's receipts, with owner, mode and time
    (cd "$app/data" && sha256sum other.txt attachments/Annika-receipt attachments/inbox/Annika-mail &&
        stat -c '%n %u:%g %a' . budget.db other.txt &&
        stat -c '%n %u:%g %a %Y' attachments/Annika-receipt attachments/inbox/Annika-mail)
}
update() { # [fault] [option]...: runs the script; its output in $tmp/output, its exit code in $code
    echo "${1:-}" > "$tmp/fault"
    shift || true
    : > "$tmp/calls"
    code=0
    # In a process group of its own, as from a terminal
    set -m
    (cd / && PATH="$bin:$PATH" HEALTH_TIMEOUT="${timeout:-20}" exec bash "$app/nas-update.sh" "$@") </dev/null >"$tmp/output" 2>&1 &
    set +m
    echo $! > "$tmp/group"
    { wait $! || code=$?; } 2>/dev/null
    : > "$tmp/fault"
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
nothing_left() { same "no update is still open" "$(find "$app/db-backups" -maxdepth 1 -name '*.txt' | wc -l)" 0; }
backups() { find "$app/db-backups" -maxdepth 1 -name 'budget-*.gz' | wc -l; }

# --- the cases -------------------------------------------------------------------------------------------------------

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
    # The same broken image is still published the next night: undone again, nothing lost
    "$tmp/add-person" Next
    publish go-rename backend-go
    update
    same "the next night: exit code" "$code" 1
    backend_is python
    same "the next night: people" "$(people)" "Annika Late Next"
    both_copied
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
    # README_DOCKER.md, "Trying the Go backend": the image's name only, the healthcheck not yet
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
    update
    same "exit code" "$code" 0
    same "5 backups" "$(backups)" 5
    same "the oldest of them" "$(find "$app/db-backups" -name 'budget-2026010*' | sort | head -n 1 | sed 's|.*/||')" budget-20260105-000000.sqlite.gz
    same "a rollback's database copy stays" "$(find "$app/db-backups" -name 'undone-20260101-000000.sqlite.gz' | wc -l)" 1
    same "and its receipt files" "$(cat "$app/db-backups/undone-files-20260101-000000/a-receipt")" kept
    same "root only" "$(stat -c %a "$app/db-backups" "$app/logs" | paste -sd ' ')" "700 700"
}

cut_off_backup() {
    local before
    start python backend
    name_image backend-go
    before=$(restarts)
    update cut-backup
    same "exit code" "$code" 1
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
    same "the backend is stopped" "$(container backend '{{.State.Running}}')" false
    same "only the file that says so is left" "$(cd "$app/db-backups" && echo *.txt)" UNDO-FAILED.txt
    update
    same "the next night: exit code" "$code" 1
    says "an earlier update couldn't be undone"
    says "$backup"
    same "the next night: still stopped" "$(container backend '{{.State.Running}}')" false
    # README_DOCKER.md, "Rolling back an update": the previous image has its name back already
    (cd "$app" && command cp -a data/attachments "db-backups/receipts-by-hand" \
        && command cp -p data/budget.db data/restored.db && gunzip -c "$backup" > data/restored.db \
        && command rm -f data/budget.db-journal data/budget.db-wal data/budget.db-shm && command mv data/restored.db data/budget.db)
    compose up -d >/dev/null 2>&1
    command rm "$app/db-backups/UNDO-FAILED.txt"
    backend_is python
    same "put back by hand: people" "$(people)" "Annika"
    untouched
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

cut_off_while_undoing() { # then someone starts the app by hand: the old version runs on the changed database
    local at
    for at in "1 docker tag sha256.*latest" "1 compose run .*family-budget restore"; do
        start python backend
        publish go-rename backend-go
        name_image backend-go
        update "cut $at"
        publish python backend-go    # at the tag it was cut just before it
        compose up -d >/dev/null 2>&1
        compose restart frontend >/dev/null 2>&1
        same "cut at \"$at\", started by hand: people" "$(people)" "Kaputt"
        "$tmp/add-person" Later
        update
        same "the next night: exit code" "$code" 1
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
    docker run --rm --name "$run-script" --user "$(id -u):$(id -g)" --group-add "$(stat -c %g /var/run/docker.sock)" \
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
        PATH="$bin:$PATH" bash "$app/nas-update.sh" </dev/null >"$tmp/second" 2>&1 || code=$?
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
    image_not_there compose_file_with_a_mistake two_at_once stale_lock only_the_frontend"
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
