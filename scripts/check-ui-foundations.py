#!/usr/bin/env python3
"""UI foundation gate for native/ui/src.

Two rules, both from the 2026-12 foundation consolidation:

1. Raw hex colors live only in the token definitions: the generated
   src/theme.ts and src/ui/foundation.ts. Feature code resolves colors
   through colors()/foundation helpers, never literals.
2. Feature code does not import nsh/base directly. It composes the
   app-owned ui layers (desktop/ui.tsx, mobile/ui.tsx, ui/foundation.ts).
   Exceptions, each documented where it lives:
   - desktop/select.tsx: Catalyst renders the native Select as a phone
     sheet, so the desktop selector anchors a Popover + Command list.
   - desktop/app.tsx: the sidebar/top-bar morph positions native Tabs
     absolutely during the transition; no ui wrapper fits that geometry.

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
    "ui/foundation.ts",  # the one hand-written token/chrome definition file
}
BASE_ALLOWED = {
    "ui/foundation.ts",
    "desktop/ui.tsx",
    "mobile/ui.tsx",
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
