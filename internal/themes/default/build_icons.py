"""Build the centered Tabler WOFF2 subset from the upstream font directory."""

import argparse
import re
from pathlib import Path
from tempfile import TemporaryDirectory

from fontTools import subset
from fontTools.merge import Merger
from fontTools.ttLib import TTFont


def center_glyphs(font, codepoints):
    glyphs = font["glyf"]
    metrics = font["hmtx"].metrics
    cmap = font.getBestCmap()
    baseline_center = font["hhea"].ascent + font["hhea"].descent
    for name in {cmap[codepoint] for codepoint in codepoints}:
        glyph = glyphs[name]
        advance, _ = metrics[name]
        # Recompute the bounds before centering because Tabler stores zero left bearings.
        glyph.recalcBounds(glyphs)
        dx = round((advance - glyph.xMin - glyph.xMax) / 2)
        dy = round((baseline_center - glyph.yMin - glyph.yMax) / 2)
        glyph.coordinates.translate((dx, dy))
        glyph.recalcBounds(glyphs)
        metrics[name] = advance, glyph.xMin


def build(source):
    directory = Path(__file__).with_name("static")
    css = (directory / "forum.css").read_text(encoding="utf-8")
    matches = re.findall(r'\.ti-[^{}]+\{[^{}]*\bcontent:\s*"\\([\da-f]+)"', css)
    remaining = {int(match, 16) for match in matches}
    if not remaining:
        raise ValueError("No Tabler codepoints found in forum.css")

    with TemporaryDirectory() as temporary:
        parts = []
        for filename in ("tabler-icons.ttf", "tabler-icons-filled.ttf"):
            with TTFont(source / filename, recalcTimestamp=False) as font:
                codepoints = remaining.intersection(font.getBestCmap())
                if not codepoints:
                    continue
                center_glyphs(font, codepoints)
                subsetter = subset.Subsetter()
                subsetter.populate(unicodes=codepoints)
                subsetter.subset(font)
                part = Path(temporary) / filename
                font.save(part)
                parts.append(part)
                remaining.difference_update(codepoints)

        if remaining:
            missing = ", ".join(f"U+{point:04X}" for point in sorted(remaining))
            raise ValueError(f"Missing Tabler glyphs: {missing}")

        with Merger().merge(parts) as font:
            # Keep the upstream timestamps so identical inputs produce identical assets.
            with TTFont(parts[0]) as first_part:
                font["head"].created = first_part["head"].created
                font["head"].modified = first_part["head"].modified
            font.recalcTimestamp = False
            font.flavor = "woff2"
            font.save(directory / "tabler-icons.woff2")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("source", type=Path, help="dist/fonts from @tabler/icons-webfont")
    build(parser.parse_args().source)
