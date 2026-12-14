# Consoles: a screen or a serial port

A server shows its boot on a console, and asks there for what it needs from a person, such as the passphrase of an encrypted drive. A console is one of two kinds, and a server may have both.

## A screen

- What a monitor and a keyboard on the server would show, graphics included.
- On a rented server you reach it from afar: the provider's remote console, such as Hetzner's KVM console, or the virtual screen of the server's management controller (iDRAC, iLO, IPMI's KVM).
- Linux calls it `tty0`.

## A serial port

- A line of plain text, like a terminal, with no graphics.
- You reach it through the management controller's Serial over LAN (`ipmitool -I lanplus -H <controller> -U <user> sol activate`), a cloud provider's "serial console", or `virsh console <vm>` for a libvirt VM.
- Linux calls the first port `ttyS0`, the second `ttyS1`.
- It has a speed that both ends must agree on, most often 115200.
- Many virtual and cloud servers have only this one.

## Which one Linux uses

- The kernel's `console=` arguments choose. With none, Linux uses only the screen.
- There may be several. The kernel's messages go to each, and the last one gets the boot's prompts:

  ```text
  console=tty0 console=ttyS0,115200n8
  ```

  shows the messages on both, and asks for the passphrase on the first serial port.

- The firmware and the boot loader choose their console on their own. Seeing GRUB's menu on a console doesn't mean the kernel will write there.
- To find which consoles a server has: the provider's documentation, or on the running server `cat /proc/cmdline` for the `console=` it booted with, and `dmesg | grep -i ttyS` for its serial ports.

## In autark8s

- The install adds no `console=`, so the installer and the installed system use the screen. That suits a server whose console is a screen.
- A server whose only console is a serial port needs `console=` added at install: [install-a-host.md](../procedures/install-a-host.md#1-a-system-to-start-from) shows how.
- Either way, a host is unlocked over SSH with `autark8s host unlock`, so a normal boot needs no console. A console is how you see a boot that stops before SSH answers: [host-boot-and-unlock.md](../troubleshooting/host-boot-and-unlock.md).
