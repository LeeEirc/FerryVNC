"""Change the disposable X11 desktop on demand, independently of RFB."""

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


frames = [pattern(0, bytes((32, 96, 196))), pattern(99, bytes((224, 144, 32)))]
label = tk.Label(root, borderwidth=0, highlightthickness=0, image=frames[0])
label.pack()
root.update()
print("ready", flush=True)
for command in sys.stdin:
    label.configure(image=frames[int(command) % 2])
    root.update()
