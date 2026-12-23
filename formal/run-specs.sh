#!/usr/bin/env bash
# TLA+ models. A *.before config is the old design and must give a
# counterexample; every other config must hold. Needs Java.
set -euo pipefail
cd "$(dirname "$0")"

jar=.cache/tla2tools.jar
sum=936a262061c914694dfd669a543be24573c45d5aa0ff20a8b96b23d01e050e88
if [ ! -f "$jar" ]; then
  mkdir -p .cache
  curl -fsSL -o "$jar" https://github.com/tlaplus/tlaplus/releases/download/v1.7.4/tla2tools.jar
fi
echo "$sum  $jar" | shasum -a 256 -c - >/dev/null

status=0
for cfg in specs/*.cfg; do
  name=$(basename "$cfg" .cfg)
  module=${name%%.*}
  log=".cache/$name.log"
  code=0
  java -XX:+UseParallelGC -cp "$jar" tlc2.TLC -nowarning -metadir ".cache/states/$name" \
    -config "$cfg" "specs/$module.tla" >"$log" 2>&1 || code=$?
  case "$name" in
    *.before) want=12; label="old design, counterexample expected" ;;
    *) want=0; label="must hold" ;;
  esac
  states=$(grep -E "distinct states found" "$log" | tail -1 | sed -E 's/.* ([0-9]+) distinct.*/\1/')
  if [ "$code" -eq "$want" ]; then
    echo "ok    $name ($label, $states distinct states)"
  else
    echo "FAIL  $name ($label, TLC exit $code, see $log)"
    status=1
  fi
done
rm -rf .cache/states specs/*_TTrace_*
exit $status
