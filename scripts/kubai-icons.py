#!/usr/bin/env python3
"""Regenerate internal/ui/icons.go glyphs from Kubai Icons (MIT) line data.

Source: icons-line JSON (weight "1.5") from a kubai-icons checkout:
    git clone https://github.com/kubai087/kubai-icons /tmp/kubai-icons
    python3 scripts/kubai-icons.py /tmp/kubai-icons/icons-line [--apply]

Mapping is by our Icon* variable name; unmapped variables keep their
existing hand-written SVG (brand marks, keycaps, tiny status dot, and
glyphs with no close Kubai equivalent). *Hover variables take the
icon's final animation frame ("f") when it differs from rest ("o").
Part kinds: line/shell render stroked, solid renders filled.
"""
import json, pathlib, re, sys

ROOT = pathlib.Path(__file__).resolve().parent.parent
TARGET = ROOT / "internal/ui/icons.go"

MAP = {
 'Activity':'activity','Alert':'triangle-alert','Archive':'archive','ArchiveMenu':'archive',
 'ArrowLeft':'arrow-left','Bell':'bell','Board':'layout-grid','Bot':'bot','BotMenu':'bot',
 'Branch':'git-branch','Chat':'message-square','Check':'check','ChevronDown':'chevron-down',
 'ChevronLeft':'chevron-left','ChevronRight':'chevron-right','Chip':'cpu','Clipboard':'clipboard',
 'Clock':'clock','Close':'x','Cloud':'cloud','Code':'code','Comment':'message-circle',
 'Down':'arrow-down','Download':'download','Enter':'corner-down-left','Esc':'x',
 'Expand':'expand','External':'external-link','Eye':'eye','File':'file','Filter':'funnel',
 'Folder':'folder','FolderMenu':'folder','Gear':'settings','Git':'git-branch',
 'GitRepo':'folder-git','Globe':'globe','Hash':'hash','Help':'circle-help','Image':'image',
 'ImageMenu':'image','Info':'info','Issue':'circle-dot','Key':'key-round','Loader':'loader-circle',
 'Lock':'lock','Memory':'brain','Mic':'mic','Minus':'minus','Monitor':'monitor','More':'more-horizontal',
 'PanelLeft':'layout-panel-left','PanelLeftClose':'panel-left-close','PanelLeftOpen':'panel-left-open',
 'PanelRight':'panel-right','Paperclip':'paperclip','Pencil':'pencil','PencilMenu':'pencil',
 'Phone':'smartphone','Play':'play','Plug':'plug','PlugOff':'unplug','Plus':'plus','PlusMenu':'plus',
 'Power':'power','Projects':'layers','Prompt':'chevron-right','Redo':'redo-2','Refresh':'rotate-cw',
 'RefreshMenu':'rotate-cw','Repo':'folder-git','Route':'route','Save':'save','SaveHover':'save',
 'Search':'search','Send':'send-horizontal','Server':'server','ServerMenu':'server',
 'SplitDiff':'columns-2','Stop':'square','StopHover':'square','Sun':'sun','Target':'target',
 'Template':'layout-template','Terminal':'terminal','Trash':'trash','TrashHover':'trash',
 'TrashMenu':'trash','Undo':'undo-2','Up':'arrow-up','Wrap':'wrap-text',
}
KEEP = {'Dot','EscapeKey','GitHub','GitHubLine','Github','Review','Worktree'}
HOVER = {'TrashHover','SaveHover','StopHover'}

def svg_for(icon_dir, name, frame):
    data = json.loads((icon_dir / f"{name}.json").read_text())
    w = data["w"]["1.5"]
    parts = w.get(frame) or w["o"]
    out = []
    for p in parts:
        if p["k"] == "solid":
            out.append(f'<path d="{p["d"]}" fill="currentColor" fill-rule="evenodd"/>')
        else:
            out.append(f'<path d="{p["d"]}" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/>')
    return '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none">' + "".join(out) + "</svg>"

def main():
    apply = "--apply" in sys.argv
    args = [a for a in sys.argv[1:] if a != "--apply"]
    icon_dir = pathlib.Path(args[0] if args else "/tmp/kubai-icons/icons-line")
    text = TARGET.read_text()
    changed = kept = 0
    for var, kubai_name in MAP.items():
        frame = "f" if var in HOVER else "o"
        try:
            new_svg = svg_for(icon_dir, kubai_name, frame)
        except FileNotFoundError:
            print(f"MISS {var} -> {kubai_name} (kept)"); kept += 1; continue
        pat = re.compile(r"(Icon" + var + r"\s*=\s*icon\(`)[^`]*(`\))")
        text, n = pat.subn(lambda m: m.group(1) + new_svg + m.group(2), text, count=1)
        if n:
            changed += 1
            print(f"{'applied' if apply else 'would map'}: {var} <- {kubai_name} ({frame})")
        else:
            print(f"NOTFOUND {var}"); kept += 1
    if apply and changed:
        if "Kubai Icons" not in text:
            note = ("// Glyphs marked in scripts/kubai-icons.py are regenerated from Kubai Icons\n"
                    "// line data (MIT, Copyright (c) 2026 Kubai087 and contributors;\n"
                    "// https://github.com/kubai087/kubai-icons). Brand marks and a few\n"
                    "// glyphs without a close Kubai equivalent remain hand-written.\n")
            text = text.replace("// The UI speaks in icons", note + "// The UI speaks in icons", 1)
        TARGET.write_text(text)
    print(f"{changed} mapped from Kubai, {kept} kept/missing")
    return 0

if __name__ == "__main__":
    sys.exit(main())
