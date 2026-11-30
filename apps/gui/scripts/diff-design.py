"""Overlay a design drawing and the app's render, and say where they disagree.

The two images come from different media (HTML in a browser, Rune on a GPU) and
different palettes, so a pixel difference would only measure colour. What must
match is *where things are*: this compares edge maps, draws the design's edges
in red and the app's in green (yellow where both agree), saves the overlay, and
then finds, per horizontal band, the vertical shift that would make the app's
edges line up with the design's. A band that only aligns after a shift is an
element whose position is wrong, and the shift is the error.

The app draws the window's title bar above the content; the drawings have no
chrome, so the app is shifted up by CHROME before the comparison (48 points).

Usage:
    python diff-design.py <design.png> <app.png> <out-dir> [chrome]
"""

from __future__ import annotations

import sys

import numpy as np
from PIL import Image

CHROME = 48
BAND = 30
SHIFT_RANGE = 12


def edges(lum: np.ndarray) -> np.ndarray:
    """Binary edge map: a pixel is an edge when it differs from a neighbour."""
    vertical = np.abs(np.diff(lum, axis=0, prepend=lum[:1]))
    horizontal = np.abs(np.diff(lum, axis=1, prepend=lum[:, :1]))
    return (vertical + horizontal) > 6.0


def alignment(a: np.ndarray, b: np.ndarray) -> tuple[float, int]:
    """The best agreement ratio and the shift that produced it, for one band."""
    best = (-1.0, 0)
    for shift in range(-SHIFT_RANGE, SHIFT_RANGE + 1):
        moved = np.roll(b, shift, axis=0)
        overlap = (a & moved).sum()
        union = (a | moved).sum()
        ratio = overlap / union if union else 1.0
        if ratio > best[0]:
            best = (ratio, shift)
    return best


def main() -> int:
    design_path, app_path, out_dir = sys.argv[1], sys.argv[2], sys.argv[3]
    chrome = int(sys.argv[4]) if len(sys.argv) > 4 else CHROME

    design = np.asarray(Image.open(design_path).convert("RGB"), dtype=np.float64).mean(axis=2)
    app_full = np.asarray(Image.open(app_path).convert("RGB"), dtype=np.float64).mean(axis=2)
    if app_full.shape[0] <= chrome:
        raise SystemExit("the app render is shorter than the chrome")
    height = min(design.shape[0] - chrome, app_full.shape[0] - chrome)
    design = design[:height]
    app = app_full[chrome : chrome + height]

    design_edges = edges(design)
    app_edges = edges(app)

    # Red where only the design has an edge, green where only the app does.
    overlay = np.zeros((height, design.shape[1], 3), dtype=np.uint8)
    overlay[design_edges] = [220, 60, 60]
    overlay[app_edges] = [60, 220, 60]
    overlay[design_edges & app_edges] = [235, 235, 120]
    Image.fromarray(overlay).save(f"{out_dir}/overlay.png")

    print(f"{'band y':>10} {'agreement':>10} {'needed shift':>13}")
    print("-" * 36)
    worst: list[tuple[int, float, int]] = []
    for top in range(0, height - BAND + 1, BAND):
        band_design = design_edges[top : top + BAND]
        band_app = app_edges[top : top + BAND]
        ratio, shift = alignment(band_design, band_app)
        worst.append((top, ratio, shift))
    # What matters first is the rows that are wrong, not the ones that are empty.
    busy = [row for row in worst if design_edges[row[0] : row[0] + BAND].sum() > 200]
    for top, ratio, shift in busy:
        flag = "ok" if shift == 0 and ratio > 0.35 else ("SHIFT" if shift else "MISMATCH")
        print(f"{top:>10} {ratio:>10.2f} {shift:>+13} {flag}")
    print("-" * 36)
    wrong = [row for row in busy if row[2] != 0]
    if wrong:
        print(f"bands needing a shift: {len(wrong)} of {len(busy)}")
        for top, ratio, shift in wrong[:12]:
            print(f"  y={top:>4}..{top + BAND:<4} shift {shift:+d}")
    else:
        print(f"bands: {len(busy)}, all align without a shift")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
