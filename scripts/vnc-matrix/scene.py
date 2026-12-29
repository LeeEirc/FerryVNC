"""Change the disposable X11 desktop on demand, independently of RFB."""

import json
import os
import subprocess
import sys
import tkinter as tk

width, height = 1280, 720
root = tk.Tk()
root.overrideredirect(True)
root.geometry(f"{width}x{height}+0+0")


def pattern(phase, marker):
    # Full-color moving texture exercises JPEG as well as lossless codecs.
    ramp = bytes(c for x in range(256) for c in (x, (3 * x) % 256, 255 - x))
    row = ramp * (width // 256 + 1)
    rows = []
    for y in range(height):
        start = 3 * ((y + phase) % 256)
        data = row[start:start + 3 * width]
        if y < 48 or y >= height - 48:
            data = marker * 48 + data[3 * 48:-3 * 48] + marker * 48
        rows.append(data)
    header = f"P6\n{width} {height}\n255\n".encode()
    return tk.PhotoImage(data=header + b"".join(rows), format="PPM")


def input_probe(token):
    """Only exercise the disposable test window and its compositor."""
    wayland = bool(os.getenv("WAYLAND_DISPLAY"))
    if wayland:
        # WayVNC uses a transient seat. The empty seat0 has no clipboard
        # in common with the one client exercising this desktop.
        seats = json.loads(subprocess.check_output(["swaymsg", "-r", "-t", "get_seats"]))
        seat, = [s["name"] for s in seats if s["capabilities"]]

    def click(event):
        if abs(event.x_root - 177) <= 1 and abs(event.y_root - 165) <= 1:
            root.focus_force()
            print("click", flush=True)

    def check_clipboard():
        if wayland:
            value = subprocess.run(
                ["wl-paste", "--seat", seat, "--no-newline"], stdout=subprocess.PIPE,
                stderr=subprocess.DEVNULL, timeout=2,
            ).stdout.decode("utf-8")
        else:
            try:
                value = root.clipboard_get()
            except tk.TclError:
                value = None  # The server may not own the selection yet.
        if value == token:
            if wayland:
                subprocess.run(["wl-copy", "--seat", seat], input=("reply-" + token).encode(),
                               stdout=subprocess.DEVNULL, timeout=2, check=True)
            else:
                root.clipboard_clear()
                root.clipboard_append("reply-" + token)
            print("copied", flush=True)
            return
        root.after(50, check_clipboard)

    def key(_):
        print("key", flush=True)
        root.after(50, check_clipboard)

    root.bind("<ButtonRelease-1>", click)
    root.bind("<KeyRelease-f>", key)
    root.update()
    print("input", flush=True)
    root.tk.createfilehandler(sys.stdin, tk.READABLE, lambda *_: root.quit())
    root.after(20000, root.quit)
    root.mainloop()


frames = [pattern(0, bytes((32, 96, 196))), pattern(99, bytes((224, 144, 32)))]
label = tk.Label(root, borderwidth=0, highlightthickness=0, image=frames[0])
label.pack()
root.update()
print("ready", flush=True)
for command in sys.stdin:
    if command.startswith("input "):
        input_probe(command[6:].strip())
        break
    label.configure(image=frames[int(command) % 2])
    root.update()
