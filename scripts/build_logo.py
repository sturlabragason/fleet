"""Build the fleet logo files (docs/img/logo*.svg, lockup*.svg).

Style: square frame, ink lines that cross and resolve into parallel lanes,
one blue lane, IBM Plex Mono Bold wordmark converted to outlines.
Run: python3 scripts/build_logo.py /path/to/IBMPlexMono-Bold.ttf docs/img
App icons for desktop notifications (internal/desktop/hicolor, ADR-337), no font needed:
     python3 scripts/build_logo.py --app-icons internal/desktop/hicolor
"""
import os
import subprocess
import sys

INK, PAPER, LANE = "#161616", "#FFFFFF", "#0033CC"
INK_D, PAPER_D, LANE_D = "#F4F4F4", "#161616", "#8AA4FF"

# The geometry of the mark, in the 96x96 icon's units. scripts/build_ascii_logo.py
# reads it too, so the terminal logo is drawn from the same lines.
STARTS = [70, 28, 62, 36, 54]  # tangled entry heights
LANES = [28, 38, 48, 58, 68]   # resolved lanes
ACCENT = 2                     # the blue lane
LANE_END = 80                  # x of the square stops


def strand(i):
    """The SVG path of strand i: in at STARTS[i], out on LANES[i]."""
    a, b = STARTS[i], LANES[i]
    return f"M8,{a} C22,{a} 26,{STARTS[(i+2)%5]} 34,{(a+b)/2} S44,{b} 52,{b} H{LANE_END}"


# Stroke weights: (ink strand, blue lane, ink stop, blue stop, frame). HEAVY is
# the same geometry with strokes thick enough to survive 16-48 px pixels.
REGULAR = (1.6, 2.6, 4, 5, 4)
HEAVY = (4.5, 7, 7, 9, 6)


def mark(ink, paper, lane, frame, weight=REGULAR):
    # 96x96 icon, square corners.
    starts, lanes, accent = STARTS, LANES, ACCENT
    wi, wl, si, sl, wf = weight
    out = [f'<rect x="{wf/2:g}" y="{wf/2:g}" width="{96-wf:g}" height="{96-wf:g}" fill="{paper}" stroke="{frame}" stroke-width="{wf}"/>']
    for i, (a, b) in enumerate(zip(starts, lanes)):
        col, w = (lane, wl) if i == accent else (ink, wi)
        d = strand(i)
        out.append(f'<path d="{d}" fill="none" stroke="{col}" stroke-width="{w}"/>')
        s = sl if i == accent else si
        out.append(f'<rect x="{80-s/2}" y="{b-s/2}" width="{s}" height="{s}" fill="{col}"/>')
    return '<g clip-path="url(#c)">' + "".join(out[1:]) + "</g>" + out[0].replace(f'fill="{paper}"', 'fill="none"'), out[0]

def word(text, size, left, baseline, color):
    from fontTools.pens.svgPathPen import SVGPathPen
    from fontTools.pens.transformPen import TransformPen
    gs, cmap, upm = FONT.getGlyphSet(), FONT.getBestCmap(), FONT["head"].unitsPerEm
    s = size / upm
    pen = SVGPathPen(gs)
    x = left
    for ch in text:
        g = gs[cmap[ord(ch)]]
        g.draw(TransformPen(pen, (s, 0, 0, -s, x, baseline)))
        x += g.width * s
    return f'<path d="{pen.getCommands()}" fill="{color}"/>', x

def svg(w, h, body, defs=True, inset=4):
    clip = f'<defs><clipPath id="c"><rect x="{inset:g}" y="{inset:g}" width="{96-2*inset:g}" height="{96-2*inset:g}"/></clipPath></defs>' if defs else ""
    return f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {w} {h}" width="{w}" height="{h}" role="img" aria-label="fleet"><title>fleet</title>{clip}{body}</svg>\n'

# Pixel sizes installed into the hicolor theme; the ones up to 48 use HEAVY.
APP_SIZES = [16, 22, 24, 32, 48, 64, 128, 256]


def app_icons(out):
    """Write the desktop app icon: scalable SVG plus PNGs (ImageMagick with librsvg)."""
    def write(path, text):
        os.makedirs(os.path.dirname(path), exist_ok=True)
        open(path, "w").write(text)
    tiles = {}
    for name, weight in {"regular": REGULAR, "heavy": HEAVY}.items():
        lines, bg = mark(INK, PAPER, LANE, "#000000", weight)
        tiles[name] = svg(96, 96, bg + lines, inset=weight[4])
    write(f"{out}/scalable/apps/fleet.svg", tiles["regular"])
    for n in APP_SIZES:
        src = tiles["heavy" if n <= 48 else "regular"]
        png = f"{out}/{n}x{n}/apps/fleet.png"
        os.makedirs(os.path.dirname(png), exist_ok=True)
        subprocess.run(["magick", "-background", "none", "-density", str(72 * n / 96 * 4), "svg:-",
                        "-resize", f"{n}x{n}", "-strip", f"PNG32:{png}"], input=src.encode(), check=True)


def main():
    if sys.argv[1] == "--app-icons":
        app_icons(sys.argv[2])
        return
    from fontTools.ttLib import TTFont
    global FONT
    FONT = TTFont(sys.argv[1])
    out = sys.argv[2]
    for suffix, (ink, paper, lane, frame) in {"": (INK, PAPER, LANE, "#000000"), "-on-ink": (INK_D, PAPER_D, LANE_D, INK_D)}.items():
        lines, bg = mark(ink, paper, lane, frame)
        icon = bg + lines
        open(f"{out}/logo{suffix}.svg", "w").write(svg(96, 96, icon))
        p, x = word("fleet", 64, 120, 70, frame if suffix else "#000000")
        open(f"{out}/lockup{suffix}.svg", "w").write(svg(int(x) + 8, 96, icon + p))


if __name__ == "__main__":
    main()
