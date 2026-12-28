// Deterministic desktop content for TestKasmColorsLab. Runs only in the lab.
#include <X11/Xlib.h>
#include <X11/Xutil.h>
#include <stdlib.h>
#include <unistd.h>

enum { width = 400, height = 336 };

int main(void) {
    Display *d = XOpenDisplay(NULL);
    if (!d) return 1;
    int screen = DefaultScreen(d);
    if (DisplayWidth(d, screen) != 1024 || DisplayHeight(d, screen) != 768 ||
        DefaultDepth(d, screen) != 24) return 2;
    Window w = XCreateSimpleWindow(d, RootWindow(d, screen), 1024 - width - 16,
                                    768 - height - 16, width, height, 0, 0, 0);
    XSetWindowAttributes attributes = {.override_redirect = True};
    XChangeWindowAttributes(d, w, CWOverrideRedirect, &attributes);
    XStoreName(d, w, "FerryVNC-WebP-Pattern");
    XSelectInput(d, w, ExposureMask);
    XImage *image = XCreateImage(d, DefaultVisual(d, screen), 24, ZPixmap, 0,
                                 NULL, width, height, 32, 0);
    if (!image || !(image->data = calloc(height, image->bytes_per_line))) return 3;
    for (int y = 0; y < height; y++) {
        for (int x = 0; x < width; x++) {
            int dx = x - width / 2, dy = y - height / 2;
            unsigned r = x * 255 / width, g = y * 255 / height;
            unsigned b = ((dx * dx + dy * dy) / 71) & 255;
            XPutPixel(image, x, y, (r << 16) | (g << 8) | b);
        }
    }
    // X closes the window on disconnect, even if the test runner exits early.
    alarm(90);
    XMapRaised(d, w);
    for (;;) {
        XEvent event;
        XNextEvent(d, &event);
        if (event.type == Expose)
            XPutImage(d, w, DefaultGC(d, screen), image, 0, 0, 0, 0, width, height);
    }
}
