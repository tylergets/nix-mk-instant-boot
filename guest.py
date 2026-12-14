"""Guest PID 1. Keep the application's controlling terminal alive across restore."""

import errno
import json
import os
import select
import socket
import struct
import termios
import threading
import time


def start(config):
    master, slave = os.openpty()
    os.fchown(slave, 1000, 1000)
    termios.tcsetwinsize(slave, (24, 80))
    pid = os.fork()
    if pid == 0:
        os.close(master)
        os.login_tty(slave)
        os.chdir("/workspace")
        os.setgroups([])
        os.setgid(1000)
        os.setuid(1000)
        argv = config["argv"]
        os.execvpe(argv[0], argv, config["env"])
    os.close(slave)
    return pid, master


def read_pty(master):
    try:
        return os.read(master, 16384)
    except OSError as error:
        if error.errno != errno.EIO:
            raise
        return b""  # Linux returns EIO after the last slave closes.


def warm_up(master, config):
    marker = (config["readyText"] or "").encode()
    delay = config["warmupMs"] / 1000
    deadline = None if marker else time.monotonic() + delay
    screen = bytearray()
    while True:
        timeout = None if deadline is None else deadline - time.monotonic()
        if timeout is not None and timeout <= 0:
            return screen
        if not select.select([master], [], [], timeout)[0]:
            return screen
        data = read_pty(master)
        if not data:
            raise RuntimeError(f"Program exited before snapshot: {screen[-2048:]!r}")
        search_from = max(0, len(screen) - len(marker))
        screen.extend(data)
        if len(screen) > 4 * 1024 * 1024:
            raise RuntimeError("Startup output exceeds 4 MiB")
        if deadline is None and screen.find(marker, search_from) >= 0:
            deadline = time.monotonic() + delay


def receive_input(stream, master):
    while header := stream.read(2):
        length = int.from_bytes(header, "big")
        if not length:
            termios.tcsetwinsize(master, struct.unpack("!HH", stream.read(4)))
            continue
        data = stream.read(length)
        while data:
            data = data[os.write(master, data) :]


def send_output(conn, data):
    conn.sendall(struct.pack("!H", len(data)) + data)


def main():
    with open("/guest.json") as f:
        config = json.load(f)
    pid, master = start(config)
    screen = warm_up(master, config)
    listener = socket.socket(socket.AF_VSOCK, socket.SOCK_STREAM)
    listener.bind((socket.VMADDR_CID_ANY, 5000))
    listener.listen(1)
    # No live vsock connections may span the snapshot boundary.
    print("INSTANT_BOOT_READY", flush=True)
    conn, _ = listener.accept()
    stream = conn.makefile("rb")
    time.clock_settime_ns(time.CLOCK_REALTIME, int.from_bytes(stream.read(8), "big"))
    threading.Thread(target=receive_input, args=(stream, master), daemon=True).start()
    for i in range(0, len(screen), 16384):
        send_output(conn, screen[i : i + 16384])
    while data := read_pty(master):
        send_output(conn, data)
    status = os.waitstatus_to_exitcode(os.waitpid(pid, 0)[1])
    conn.sendall(struct.pack("!HB", 0, status if status >= 0 else 128 - status))
    # Let the host tear down the VM after receiving the final frame.
    threading.Event().wait()


main()
