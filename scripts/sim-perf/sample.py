#!/usr/bin/env python3
"""Sample simulator app + host CPU/RSS and app-container size once per interval.

Usage: sample.py <app-pid> <host-pid> <max-seconds> <out.json> [interval]
       [--container <path>] [--until-stable <seconds>]

Writes JSON rows: t, app_cpu_pct (of one core), host_cpu_pct, app_rss_mb,
container_mb/container_files when --container is given. With --until-stable,
stops after the container size is unchanged for that many seconds (min 20s).
"""
import subprocess, time, sys, json, pathlib

def cputime(pid):
    try:
        out = subprocess.run(["ps", "-o", "time=", "-p", str(pid)],
                             capture_output=True, text=True).stdout.strip()
        p = out.split(":")
        if len(p) == 3: return int(p[0])*3600 + int(p[1])*60 + float(p[2])
        if len(p) == 2: return int(p[0])*60 + float(p[1])
        return float(p[0])
    except Exception:
        return None

def rss(pid):
    try:
        return int(subprocess.run(["ps", "-o", "rss=", "-p", str(pid)],
                                  capture_output=True, text=True).stdout.strip()) * 1024
    except Exception:
        return 0

def container_stats(root):
    total = 0; n = 0
    for p in root.rglob("*"):
        if p.is_file():
            n += 1
            try: total += p.stat().st_size
            except OSError: pass
    return total, n

def main():
    args = sys.argv[1:]
    app_pid, host_pid = int(args[0]), int(args[1])
    max_s, out = float(args[2]), pathlib.Path(args[3])
    interval = 1.0
    container = None
    until_stable = 0.0
    i = 4
    while i < len(args):
        if args[i] == "--container" and i + 1 < len(args):
            container = pathlib.Path(args[i+1]); i += 2
        elif args[i] == "--until-stable" and i + 1 < len(args):
            until_stable = float(args[i+1]); i += 2
        else:
            interval = float(args[i]); i += 1
    rows = []
    t0 = time.time()
    pa, ph, pt = cputime(app_pid), cputime(host_pid), time.time()
    last_size, stable_since = -1, None
    while time.time() - t0 < max_s:
        time.sleep(interval)
        now = time.time(); dt = now - pt
        a, h = cputime(app_pid), cputime(host_pid)
        row = {"t": round(now - t0, 1),
               "app_cpu_pct": round(100*(a-pa)/dt, 1) if a is not None and pa is not None else -1,
               "host_cpu_pct": round(100*(h-ph)/dt, 1) if h is not None and ph is not None else -1,
               "app_rss_mb": round(rss(app_pid)/1e6, 1)}
        if container is not None:
            size, n = container_stats(container)
            row["container_mb"] = round(size/1e6, 2)
            row["container_files"] = n
            if size != last_size:
                last_size = size; stable_since = now
            elif until_stable and stable_since and now - stable_since >= until_stable and now - t0 > 20:
                print("STABLE", flush=True)
                rows.append(row); break
        pa, ph, pt = a, h, now
        rows.append(row)
        print(json.dumps(row), flush=True)
    out.write_text(json.dumps(rows, indent=1))
    print("DONE", len(rows))

if __name__ == "__main__":
    main()
