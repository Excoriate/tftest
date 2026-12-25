"""Render the README GIF from fresh CLI runs. Run via just demo."""
import html
import subprocess
import tempfile
from pathlib import Path

# The caption explains what to look for; the lines are what a terminal shows.
PRETTY = " --format pretty --color never"
SCENES = [
    ("Check the rule itself", "lint examples/broken", PRETTY, 1,
     "A missing ] breaks the pattern, even inside can()."),
    ("Check the examples", "test inputs examples/names", PRETTY, 0,
     "A rejection counts as a pass when the case expects it."),
    ("Find the missing tests", "mutate --suite examples/weak.yaml", PRETTY, 1,
     "Both edge changes survived. The suite misses the exact limits."),
    ("Test both limits", "mutate examples/names", PRETTY, 0,
     "Adding abc and abcdefgh catches both changes."),
    ("Ask for more cases", "suggest examples/names", "", 0,
     "It shows what the module does today. You decide if that is right."),
]
MINT, VIOLET, PAPER, RED = "#68f4d0", "#b6a3ff", "#f0efff", "#ff998d"
MAX_LINES, MAX_WIDTH, LINE = 20, 84, 22


def label(x, y, text, color=PAPER, size=20, mono=True):
    family = "Menlo,monospace" if mono else "Helvetica Neue,sans-serif"
    return (f'<text x="{x}" y="{y}" fill="{color}" font-family="{family}" '
            f'font-size="{size}" xml:space="preserve">{html.escape(text)}</text>')


def line_color(text):
    if text.startswith("PASS"):
        return MINT
    if text.startswith(("FAIL", "ERROR")):
        return RED
    if text.lstrip().startswith("#") or text.startswith("tftest:"):
        return VIOLET
    return PAPER


def frame(step, cmd, lines, complete):
    title, _, _, _, caption = SCENES[step]
    art = ['<svg xmlns="http://www.w3.org/2000/svg" width="1040" height="694">',
           '<rect width="1040" height="694" rx="18" fill="#10132b"/>',
           '<rect x="22" y="95" width="996" height="526" rx="13" fill="#080b1b"/>',
           label(40, 56, "TFTest", MINT, 29, False),
           label(161, 56, title, PAPER, 29, False),
           label(904, 54, f"0{step+1} / 05", VIOLET),
           label(43, 141, "$", MINT, 23),
           label(76, 141, "tftest " + cmd, PAPER, 23)]
    for i, text in enumerate(lines):
        art.append(label(43, 184 + i * LINE, text, line_color(text), 18))
    if complete:
        art.append(label(40, 664, caption, PAPER, 23, False))
    for i in range(len(SCENES)):
        fill = MINT if i <= step else "#353851"
        art.append(f'<rect x="{40+i*194}" y="77" width="184" height="3" fill="{fill}"/>')
    return "".join(art) + "</svg>"


def record(directory):
    frames = []
    for step, (_, cmd, flags, expected, _) in enumerate(SCENES):
        run = subprocess.run(["./bin/tftest", *(cmd + flags).split()], capture_output=True, text=True)
        # The commands that print YAML add one note on stderr. A report has none.
        if run.returncode != expected or bool(run.stderr) != (not flags):
            raise RuntimeError(f"Cannot record {cmd}: {run}")
        lines = (run.stdout + run.stderr).splitlines()
        if not 2 <= len(lines) <= MAX_LINES or max(map(len, lines)) > MAX_WIDTH:
            raise ValueError(f"Output does not fit the recording: {cmd}")
        for index, (typed, visible, delay) in enumerate([
            (cmd.split()[0] + "▌", [], 25), (cmd, [], 55),
            (cmd, lines[:1], 40), (cmd, lines, 480),
        ]):
            path = directory / f"{step}-{index}.png"
            svg = frame(step, typed, visible, visible == lines)
            subprocess.run(["rsvg-convert", "-o", path], input=svg.encode(), check=True)
            frames.extend(["-delay", str(delay), path])
    subprocess.run(["magick", *frames, "-background", "#10132b", "-alpha", "remove",
                    "+dither", "-colors", "80", "-layers", "Optimize", "-loop", "0",
                    "img/tftest-demo.gif"], check=True)


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as tmp:
        record(Path(tmp))
