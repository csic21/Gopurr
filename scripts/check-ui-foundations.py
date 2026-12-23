#!/usr/bin/env python3
"""UI foundation gate for native/ui/src.

Two rules, both from the 2026-12 foundation consolidation:

1. Raw hex colors live only in the generated token snapshot src/theme.ts
   (sourced from internal/app/theme.go -> theme.json). Feature code and
   ui/foundation.ts resolve colors through colors()/foundation helpers.
2. Feature code does not import nsh/base directly. It composes the
   app-owned ui layers (desktop/ui.tsx, desktop/tooltip.tsx,
   mobile/ui.tsx, ui/foundation.ts).
   Exceptions, each documented where it lives:
   - desktop/select.tsx: the desktop Select wrapper styles NSH's Select
     trigger/popup and forces popover presentation on Catalyst hosts.
   - desktop/app.tsx: the sidebar/top-bar morph positions native Tabs
     absolutely during the transition; no ui wrapper fits that geometry.
   - mobile/toast.ts: the headless ToastManager lifecycle behind mobile/ui's
     ToastHost wrapper.

Fixtures (src/fixture.ts, src/desktop/fixture.ts) carry demo data, not
presentation literals, and are out of scope.
"""

import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
SRC = ROOT / "native" / "ui" / "src"

HEX_ALLOWED = {
    "theme.ts",  # generated palette snapshot
}
BASE_ALLOWED = {
    "ui/foundation.ts",
    "ui/primitives.tsx",
    "desktop/ui.tsx",
    "desktop/tooltip.tsx",
    "mobile/ui.tsx",
    "mobile/toast.ts",
    "desktop/select.tsx",
    "desktop/app.tsx",
}
FIXTURES = {"fixture.ts", "desktop/fixture.ts"}

HEX = re.compile(r"#[0-9a-fA-F]{6,8}")
BASE_IMPORT = re.compile(r"""from\s+["']nsh/base["']""")

failures = []
for path in sorted(SRC.rglob("*")):
    if path.suffix not in (".ts", ".tsx"):
        continue
    if any(part.startswith(".") for part in path.relative_to(SRC).parts):
        continue
    rel = path.relative_to(SRC).as_posix()
    if rel in FIXTURES:
        continue
    text = path.read_text(encoding="utf-8")
    if rel not in HEX_ALLOWED:
        for lineno, line in enumerate(text.splitlines(), 1):
            if HEX.search(line):
                failures.append(f"{rel}:{lineno}: raw color outside theme definitions: {line.strip()[:100]}")
    if rel not in BASE_ALLOWED and BASE_IMPORT.search(text):
        failures.append(f"{rel}: direct nsh/base import; compose the ui layer instead")

if failures:
    print("UI foundation gate failed:")
    for failure in failures:
        print(f"  {failure}")
    sys.exit(1)
print("UI foundation gate passed: colors only in theme definitions, nsh/base only in ui wrappers.")
