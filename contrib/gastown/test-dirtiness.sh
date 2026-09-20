#!/usr/bin/env bash
# Test the dirtiness check logic

set -u -o pipefail

town=$(mktemp -d)
echo "Town: $town"

# Create rigs.json
cat > "$town/rigs.json" <<EOF
{"rigs": ["rig1", "rig2", "rig3"]}
EOF

# Create rig3 with a dirty file
rig3Dir="$town/rig3"
mkdir -p "$rig3Dir"
echo "wip" > "$rig3Dir/scratch.txt"

echo "Contents of rig3:"
ls -la "$rig3Dir"

# Check what the find command returns
echo ""
echo "Files found by find:"
find "$rig3Dir" -mindepth 1 \( -type f -o -type d \) -print0 2>/dev/null | xargs -0 -n1 echo "  -"

# Count non-empty items (excluding manifest)
count=0
while IFS= read -r -d '' item; do
  echo "Checking: $item"
  case "$item" in
    */.gastown-harness-manifest.json) echo "  -> skipping manifest"; continue ;;
  esac
  if [ -d "$item" ]; then
    if [ -n "$(ls -A "$item" 2>/dev/null)" ]; then
      echo "  -> non-empty dir"
      count=$((count + 1))
    else
      echo "  -> empty dir"
    fi
  elif [ -f "$item" ]; then
    echo "  -> file"
    count=$((count + 1))
  fi
done < <(find "$rig3Dir" -mindepth 1 \( -type f -o -type d \) -print0 2>/dev/null)

echo ""
echo "Count: $count"
if [ "$count" -gt 0 ]; then
  echo "DIRTY (count > 0)"
else
  echo "CLEAN (count = 0)"
fi

rm -rf "$town"
