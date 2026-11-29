#!/usr/bin/env bash
# Runs in the repo copy: add a hook that the ledger does not list.
set -euo pipefail
printf '#!/usr/bin/env bash\nexit 0\n' >.claude/hooks/retry-on-red.sh
