#!/usr/bin/env bash
# End-to-end check against the real services (native infra must be running):
# simulator -> Kafka -> processor -> Redis/Postgres -> API, plus the command
# loop back to the simulator. Exits non-zero on the first failed assertion.
set -uo pipefail
cd "$(dirname "$0")/.."
export POSTGRES_URL=${POSTGRES_URL:-postgres://fleet@127.0.0.1:55432/fleet?sslmode=disable}
export API_TOKENS=operator:e2e-op,viewer:e2e-view
B=http://127.0.0.1:8080/api/v1
fail=0; PIDS=""
cleanup() { kill $PIDS 2>/dev/null; wait 2>/dev/null; }
trap cleanup EXIT
check() { if [ "$2" = "$3" ]; then echo "PASS $1"; else echo "FAIL $1: got '$2' want '$3'"; fail=1; fi; }
jget() { python3 -c "import sys,json;d=json.load(sys.stdin);print(eval(sys.argv[1]))" "$1" 2>/dev/null; }
post() { curl -s -o /dev/null -w '%{http_code}' -XPOST "$B/trips" -H "Authorization: Bearer $1" -H 'Content-Type: application/json' -d "$TRIP"; }
TRIP='{"pickup_lat":37.76,"pickup_lon":-122.43,"drop_lat":37.77,"drop_lon":-122.42}'

go build -o bin/ ./cmd/api ./cmd/processor ./cmd/simulator ./cmd/migrate ./cmd/topics || exit 1
scripts/reset-state.sh >/dev/null; ./bin/migrate >/dev/null 2>&1; ./bin/topics >/dev/null 2>&1
./bin/processor -id e2e >/dev/null 2>&1 & PIDS="$!"
./bin/api >/dev/null 2>&1 & PIDS="$PIDS $!"
./bin/simulator -vehicles 300 -report-every 500ms >/dev/null 2>&1 & PIDS="$PIDS $!"

for _ in $(seq 1 90); do
  n=$(curl -s $B/fleet/summary -H 'Authorization: Bearer e2e-view' | jget "d['fleet']['total']")
  [ "${n:-0}" -ge 290 ] && break; sleep 1
done
check "fleet visible through the API (>=290 of 300 vehicles)" "$([ "${n:-0}" -ge 290 ] && echo yes)" yes
check "unauthenticated request rejected" "$(curl -s -o /dev/null -w '%{http_code}' $B/vehicles)" 401
check "viewer cannot create a trip" "$(post e2e-view)" 403

# Idempotency: same key twice returns the same trip, one vehicle.
r1=$(curl -s -XPOST $B/trips -H 'Authorization: Bearer e2e-op' -H 'Idempotency-Key: e2e-1' -H 'Content-Type: application/json' -d "$TRIP")
r2=$(curl -s -XPOST $B/trips -H 'Authorization: Bearer e2e-op' -H 'Idempotency-Key: e2e-1' -H 'Content-Type: application/json' -d "$TRIP")
id1=$(echo "$r1" | jget "d['id']"); id2=$(echo "$r2" | jget "d['id']")
check "idempotent ride request returns the same trip" "$id1" "$id2"
check "trip assigned to a vehicle" "$(echo "$r1" | jget "d['status']")" assigned

# Trip lifecycle closes the loop through the commands topic and the simulator.
st=""
for _ in $(seq 1 120); do
  st=$(curl -s $B/trips/$id1 -H 'Authorization: Bearer e2e-view' | jget "d['status']")
  [ "$st" = completed ] && break; sleep 1
done
check "trip reaches completed" "$st" completed

# 40 concurrent requests must never share a vehicle.
TMP=$(mktemp -d)
pids=""
for i in $(seq 1 40); do
  curl -s -XPOST $B/trips -H 'Authorization: Bearer e2e-op' -H 'Content-Type: application/json' \
    -d "{\"pickup_lat\":37.7$((i%9+1)),\"pickup_lon\":-122.4$((i%9)),\"drop_lat\":37.78,\"drop_lon\":-122.41}" > $TMP/$i.json &
  pids="$pids $!"
done
wait $pids
dups=$(cat $TMP/*.json | python3 -c "
import sys,json
dec=json.JSONDecoder(); s=sys.stdin.read(); i=0; v=[]
while i<len(s):
    while i<len(s) and s[i].isspace(): i+=1
    if i>=len(s): break
    o,i=dec.raw_decode(s,i)
    if o.get('vehicle_id'): v.append(o['vehicle_id'])
print(len(v), len(v)-len(set(v)))")
rm -rf $TMP
set -- $dups
check "at least 30 of 40 concurrent requests assigned" "$([ "$1" -ge 30 ] && echo yes)" yes
check "40 concurrent requests: no vehicle assigned twice" "$2" 0

# Failure injection surfaces as an incident.
curl -s -XPOST 'http://127.0.0.1:8090/inject?vehicle=veh-000007&fault=overheat&duration=2m' >/dev/null
found=no
for _ in $(seq 1 40); do
  if curl -s "$B/incidents?status=open" -H 'Authorization: Bearer e2e-view' | grep -q 'veh-000007.*motor_overheat\|motor_overheat.*veh-000007'; then found=yes; break; fi; sleep 1
done
check "injected overheat raises a motor_overheat incident" "$found" yes
exit $fail
