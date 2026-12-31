# End-to-end tests

These tests run the real `go-sing.exe` on a real Windows desktop, inside a virtual
machine. They start it the way a user does, press its buttons, and then check what
happened to the sing-box process, to the network, and to the files next to the
executable. One part of them uses the real sing-box with a TUN device and sends
traffic through it.

```
e2e/vm/build-image.sh        # once: installs Windows into a VM image, unattended
e2e/run.sh                   # builds go-sing and the tests, runs them in the VM
e2e/run.sh -test.run Quit    # only the tests whose name contains "Quit"
```

The run prints every test as it finishes and ends with a list of the failed ones.
The full log and the screenshots are in `.vm/results/<target>/<time>/`. All tests
together take about twenty minutes on an Apple Silicon Mac, and a little over
half an hour in GitHub Actions.

## What you need

| Host | Install | Default target |
|------|---------|----------------|
| macOS on Apple Silicon | `brew install go qemu wimlib xorriso mingw-w64` | `win11-arm64` |
| Linux on x86-64 with KVM | `apt install golang qemu-system-x86 qemu-utils ovmf wimtools xorriso libarchive-tools gcc-mingw-w64-x86-64` | `win10-x64` |

About 35 GB of disk space for each target. Everything large goes to `.vm/`, which
git ignores; set `GOSING_VM_DIR` to keep it somewhere else.

## Targets

| Target | Windows | Runs at full speed on |
|--------|---------|-----------------------|
| `win11-arm64` | Windows 11 Pro 24H2, ARM64 | Apple Silicon (HVF) |
| `win10-x64` | Windows 10 Pro 22H2, x64 | x86-64 Linux (KVM) |
| `win11-x64` | Windows 11 Pro 24H2, x64 | x86-64 Linux (KVM) |

go-sing is built for x64, as the released executable is. On `win11-arm64` Windows
runs it, and the x64 sing-box, through its own x64 emulation, which is how go-sing
runs on an ARM laptop.

A target whose architecture differs from the host's still works, because QEMU then
emulates the processor, but it is ten or more times slower: the installation takes
hours, and the tests stretch their timeouts by a factor of ten.

At full speed the VM has the host's own processor. On an AMD host, QEMU before
10.1 also shows the guest a capability bit that only Intel processors have
(`arch-capabilities`), and Windows 11 24H2 then stops with the blue screen
UNSUPPORTED PROCESSOR, as it did on GitHub's runners with AMD EPYC processors and
QEMU 8.2. So on an AMD host the VM gets the host's processor without that bit
(`vm_hardware` in `vm/lib.sh`), which is what QEMU does by itself from 10.1 on.
A generic processor is no way round it: with `qemu64` and the flags of
x86-64-v3, Windows 11 installed, but in each of three runs the VM stopped
answering between 6 and 18 minutes into the tests.

Pass the target as the first argument of either script: `e2e/run.sh win10-x64`.

## The Windows image

`build-image.sh` downloads Windows from the catalog that Microsoft's own Media
Creation Tool uses, checks its checksum, and installs it with an answer file
(`vm/autounattend.xml`). The copy is not activated; Windows does not need
activation for anything the tests do.

The image is built in three layers, so that each slow step is done once:

| Layer | Files in `.vm/images/<target>/` | What is in it | Rebuilt when |
|-------|---------------------------------|---------------|--------------|
| Windows | `windows.qcow2` | Windows as Setup leaves it, plus what `vm/bootstrap.ps1` adds at the first logon: an OpenSSH server and the automatic logon | the Windows release, the answer file or `bootstrap.ps1` changes |
| Settings | `base.qcow2` | Only the difference to the layer below: what `vm/provision.ps1` changes, which the build script runs over SSH | `provision.ps1` or `set-display.ps1` changes |
| Running machine | `live.state`, `live.qcow2` | The machine booted, logged on and paused: its memory, and what the boot wrote to the disk | the layer below, QEMU, the host's processor or the VM's size changes |

Each layer carries a key, a checksum of everything it is made from. A run of
`build-image.sh` compares the keys and rebuilds only the layers that are out of
date. Installing Windows takes about 25 minutes on an Apple Silicon Mac; the
settings layer takes about a minute and a half, so a change to `provision.ps1`
no longer costs a new installation; saving the running machine takes under a
minute. `build-image.sh <target> --reinstall` starts from nothing.

Every test run gets a throwaway layer of its own on top, so nothing a test does can
leak into the next run, and a run never waits for a copy of the image. The run
does not boot Windows: QEMU loads the saved memory and the machine carries on at
its desktop, which takes about 4 seconds on an Apple Silicon Mac where a boot
takes 15 to 20. The saved memory fits only the QEMU version, the processor and
the VM size it was made with; when one of them differs, `vm.sh up` says so and
boots `base.qcow2` instead, and the next `build-image.sh` saves a new one.
`GOSING_VM_LIVE=0` turns the third layer off.

The virtual machine has no network while the image is built. Windows therefore
cannot start downloading updates in the middle of the build, and what the image
contains does not depend on what Microsoft's servers hand out that day.

What the two scripts set up:

- an OpenSSH server, reachable only through a port forwarded to `127.0.0.1` on
  the host, with a key that is generated next to the image;
- the user `gosing`, an administrator who is logged on automatically, so that
  there is always a desktop for go-sing's window;
- UAC left on, so that a normal launch of go-sing is not elevated, exactly as on a
  user's PC. Only the consent prompt is off, because nobody is there to click it.
  The tests in `uac_test.go` switch the prompt back on and answer it with real
  key presses;
- a second volume `R:`, for the tests that run go-sing from the root of a drive;
- Windows Update, the search indexer, scheduled maintenance, the lock screen and
  standby off; Defender told to leave `C:\e2e` alone.

## How a run works

1. `run.sh` cross-compiles `go-sing.exe`, the stand-in sing-box (`fakebox`) and
   the test program, and downloads what else the VM needs: the real sing-box;
   Mesa's software OpenGL, because the VM has no graphics card for go-sing's
   window; go-sing 1.1 and 1.2 as released, for the upgrade tests; and Inno
   Setup, with what `installer/stage.py` puts together for go-sing's installer.
2. It copies them to `C:\e2e\bin`, builds go-sing's installers there (see "The
   installer" below), and starts the test program as a scheduled task
   of the logged-on user. A program started over SSH runs in a session without a
   desktop, where go-sing's window cannot exist. Over one SSH connection
   `vm/follow-tests.ps1` then prints the program's log as it grows, and at the end
   how the program ended.
3. The test program runs without administrator rights, like a user's programs. For
   what needs those rights it starts a second copy of itself elevated, the agent
   (`tests/agent.go`), and talks to it over a loopback connection.
4. Each test gets a folder of its own with `go-sing.exe` in it, and a local web
   server that plays the three servers go-sing talks to: the one with the delivery
   config, the one with the sing-box release, and the subscription page.

Most tests exist twice, as `…/user` and `…/admin`. In `user` go-sing is started
normally and has to ask Windows for administrator rights for the process that
runs sing-box; in `admin` go-sing itself runs as administrator and needs no
prompt.

### How the tests see and press things

go-sing draws its window with OpenGL, so there are no native buttons for a testing
tool to find. When the variable `GO_SING_AUTOMATION` holds a loopback address,
go-sing serves a small HTTP endpoint there (`ui/automation.go`) that reports what
the window shows and presses a button on the user interface thread, the way a
click does. Without the variable the endpoint does not exist. One test,
`TestMouseClicksReachTheButtons`, clicks with the real mouse instead, to show that
the endpoint stands for something a user can do.

`GO_SING_DELIVERY_URL` points go-sing at the test's delivery config.

### The two sing-boxes

- `fakebox` accepts sing-box's command line, records how it was started (its
  arguments, working directory, whether it is elevated, whether it has a visible
  console window), and then follows a script from the config it was given: print
  these lines, exit with this code, write twenty thousand log lines, ignore the
  request to shut down. When it is asked to shut down it also records that, which
  is how a test tells an orderly end from a kill. The tests about starting,
  stopping, closing and updating use it.
- The real sing-box runs in `tunnel_test.go` and `upgrade_test.go`, with a
  config shaped like the one users get: a TUN device that takes over the routing
  table and the DNS. Its way out is a SOCKS server inside the test program,
  behind which a web site and a DNS server live at addresses reserved for
  documentation. A request can reach them only by travelling through sing-box,
  which is how the tests know that the VPN carries traffic.

  Each of these requests has a connection of its own, and the test program
  closes it before the web site does (`fetchFrom`). The order matters.
  sing-box's network stack (`stack: gvisor`) keeps a connection that it was the
  first to close for one more minute, and in that minute it drops a new
  connection from the same port to the same address without an answer, so the
  request fails when its time is up, or after the 21 seconds that Windows waits.
  Windows gives a port out again at once when the other side was the first to
  close, and although it takes port numbers in turn, its numbering jumps several
  times in the first seconds after the tunnel's device has appeared, so that a
  little later it walks through ports that it used a moment ago. A port whose
  connection the program closed first is one that Windows itself keeps back for
  two minutes. So no test meets the lost connection any more, but a program of
  the user's that lets the far side close first still can: it is a limit of a
  profile with this stack, and sing-box's `mixed` and `system` stacks answered
  such a connection at once when they were tried.

  sing-box does not wait for Windows to finish the network device that it has
  just made. On Windows 11 in GitHub Actions it once set the device up too early
  and ended with `configure tun interface: Element not found`; go-sing showed
  the error and was ready for another Start. go-sing now starts sing-box again
  by itself when it ends that way before it is up, but the tunnel tests still
  start the VPN with `tunnelScenario.start`, which presses Start up to twice
  more when sing-box ended with that message and go-sing reported it, and notes
  each such try.

### The installer

Inno Setup runs on Windows only, so `vm/build-installers.ps1` builds go-sing's
installer in the VM, from `installer/go-sing.iss` and the `go-sing.exe` under
test. A machine without Inno Setup gets the one that `installer/inno-setup.env`
names first, in `C:\e2e\inno`. Three installers come out:

- `setup-real` is built as a release is: with the sing-box that
  `delivery/delivery_config.json` names, and compressed.
- `setup` has `fakebox` in the place of `sing-box.exe` and is not compressed,
  which saves most tests the time.
- `setup-older` passes for an earlier release, for the tests of an upgrade: it
  says that it installs version 0.9.0, and its `sing-box.exe` is `fakebox` with
  some bytes after it. Its `go-sing.exe` is the one under test, as there is no
  earlier go-sing that came with an installer.

`installer_test.go` runs them, and the uninstaller, without their windows and
through the agent, as a user who has answered Windows' prompt does. go-sing in
Program Files is then started without administrator rights, as the Start menu
starts it. The tests install over a go-sing that runs from a folder of its own
(the one under test, and go-sing 1.2 as released, which is driven like the one
under test), over go-sing 1.1 with its VPN up, over the VPN that go-sing 1.1
left running when it was quit, and over an installed go-sing of the earlier
version with its VPN up. They leave a go-sing that does not run
where it is, and have it running while the installed one is uninstalled. They
try, as a program without administrator rights, to change what the installed
go-sing runs and writes with those rights, and they ask the installer for a
folder outside Program Files, which it has to refuse.

`installer_trouble_test.go` puts something in the way and checks that the
installer or the uninstaller says why it gives up, changes nothing that it
cannot finish, and does its work once the way is free:

- A go-sing that cannot be ended. The test becomes the debugger of go-sing's
  process and answers nothing that Windows reports about it; Windows waits for
  that answer before it lets the process end, whoever ends it. A program that
  hangs in a driver behaves like that.
- A file that another program has open: `sing-box.exe` in Program Files during
  an upgrade, a file in a folder that a user made in ProgramData under go-sing's
  name, and a file of the go-sing that the installed one is to remove. The test
  opens the file as a program does that reads it and lets nobody else write to
  it or remove it meanwhile.
- No `go-sing.exe` in Program Files when go-sing is uninstalled.
- No administrator rights for whoever runs `go-sing.exe setup ...`.

The machine has one Program Files for all tests, so each of these tests takes
go-sing off the machine when it ends, and before it starts if an earlier one
was cut short. The uninstaller leaves what it did not install: the two Mesa
libraries that the tests copy beside `go-sing.exe`, and `fakebox`'s records.

`installer_users_test.go` goes through the installer and the uninstaller in
their windows. Both run with administrator rights, so the agent reads what
their pages say and presses their buttons, in Inno Setup's English. One test
takes what the wizard offers, has its last page start go-sing, which must run
without administrator rights as the user who started the installer, and
removes go-sing as Windows' list of installed apps does. Another puts a
go-sing that cannot be ended in the way of both, which they must name in their
window.

Two tests make a second user of the machine, without administrator rights, for
as long as the test runs. A copy of the test program runs as that user
(`CreateProcessWithLogonW`), and starts that user's programs on the same
screen. The installer must stop that user's go-sing and leave its subscription
to them. That user can also install go-sing, start the VPN and uninstall
go-sing when an administrator types a password into Windows' prompt. The tests
type the password of the machine's user, which `run.sh` passes as
`-e2e.password`, with key presses from the host, as `uac_test.go` answers the
elevation prompt. Windows lets one go-sing run in a session at a time, and both
users' programs run in the machine's one session, so their go-sings take
turns; on a PC, each user has a session of their own.

The tests that run the installer without its windows have no "Retry" to press:
where Setup would ask its user what to do about a file that it cannot replace,
it gives up.

### go-sing 1.1

`upgrade_test.go` puts the go-sing under test in the place of go-sing 1.1, as a
user who downloads the new version does. It runs the released `go-sing.exe` of
1.1 with the address of the test's server written over its built-in delivery URL;
the two are of the same length, so nothing else in the program changes. 1.1
downloads sing-box and saves the subscription's config by itself. For its Start
and Stop buttons the test does what they do: an elevated `cmd.exe` that runs
sing-box and writes its output into `logs\sing-box.log`, and an elevated
`taskkill /F`. So a user can come to the new go-sing with a sing-box that 1.1
ended by force a moment ago, or with one that still runs from go-sing's folder,
because 1.1's Quit in the tray menu leaves it running. The test also starts the
new go-sing from a folder of its own while 1.1's sing-box still runs from the
old one, and as `go-sing (1).exe`, the name a browser gives a second download,
next to a 1.1 that still runs: there the new go-sing must refuse to run, in a
box of its own, which the test finds and closes.

On Windows 10, for a while after a sing-box was ended by force, Windows refuses
the next sing-box its network device, although the old one is no longer among
the network adapters: sing-box waits 15 seconds and ends with `configure tun
interface: Cannot create a file when that file already exists`. go-sing then
starts sing-box again, and the test notes how often that happened before
traffic flowed. Windows 11 has not refused a device in these tests.

## Options

| Variable | Effect |
|----------|--------|
| `GOSING_VM_REUSE=1` | Use the VM that is already running and leave it running. With `e2e/vm/vm.sh <target> up` before, this saves the boot on every run. |
| `GOSING_E2E_APP=<file>` | Test this `go-sing.exe` and not a build of the working tree. |
| `GOSING_E2E_SCALE=<n>` | Multiply the tests' timeouts. |
| `GOSING_E2E_RESULTS=<dir>` | Where to put the log and the screenshots. |
| `GOSING_VM_GUI=1` | Show the VM's screen in a window. |
| `GOSING_VM_CPUS`, `GOSING_VM_MEM` | The VM's size; 4 processors and 6G by default. |
| `GOSING_VM_LIVE=0` | Boot Windows for every run and save no running machine. |
| `GOSING_VM_INSTANCE=<name>` with `GOSING_VM_SSH_PORT=<port>` | A second VM of the same target, for a run beside another one. Both continue the same saved machine, each on a throwaway layer of its own. |

`e2e/vm/vm.sh <target> ssh` opens PowerShell on the VM, `screenshot <file>` saves
its screen, `down` shuts it down.

## When a test fails

The log names the check that did not hold and then shows what go-sing's log window
said, go-sing's standard error, the end of `sing-box.log`, and the processes that
were running. A screenshot of the moment is in `screens/`, named after the test.
The test's folder is kept in the VM under `C:\e2e\work`.

A test that has not ended after ten minutes is stuck: the test program writes the
stack of every goroutine to the log, counts the test as failed and ends with exit
code 3. A test can also leave a process that nothing can end, which would fail
every test after it: that test counts as failed too, and the test program ends
with exit code 4. When such a process is found only as the next test starts,
nothing says which test left it, and no test counts as failed for it; the same
goes for the tunnel's network device, which a sing-box that was ended by force
gives up a while later, when a tunnel test still finds it after 90 seconds. In all
these cases `run.sh` starts a fresh machine and runs the tests that have no
result yet, so such a test costs only itself. The log and the summary then cover
every part of the run, the summary says under `FRESH MACHINE` why each one was
needed (`restarts.txt` in the results keeps that), and the run fails whatever its
last part says.

A test that passes can still have something to report, such as a sing-box that
needed a second Start: it writes a line that starts with `NOTE:`
(`scenario.note`), and the summary repeats these lines under `NOTE`.

`run.sh` gives up, and the tests after the stop do not run, when a fresh machine
adds no result, when five fresh machines were not enough, and with
`GOSING_VM_REUSE`, where the machine is not `run.sh`'s to restart. The summary
says so under `STOPPED EARLY` (`stopped.txt` in the results keeps that).

To try all this, `-e2e.spoil=stuck:<test>` makes that test hang and shortens the
wait for it to 15 seconds, `-e2e.spoil=after:<test>` makes the test program act
as if that test had left such a process, `-e2e.spoil=before:<test>` as if one
were found when that test starts, and `-e2e.spoil=device:<test>` as if that
tunnel test had found the network device still there.

`run.sh` ends a run when the VM has stopped, or has not answered for ten minutes,
thirty when it is emulated; while the tests run, that count starts when SSH
gives up the connection that follows their log, about two minutes after the VM
froze. Of a VM that does not answer it then writes into the log what QEMU says of the
machine, whether its SSH port still answers and what its screen reads, and keeps
the screen as `screens/vm-does-not-answer.png`; of a VM that has stopped, the end
of what QEMU wrote.

## A film and a picture of every test

`e2e/run.sh -e2e.record` also puts a film (`<test>.mp4`) and a picture
(`<test>.png`) of every test into `screens/`. It needs `ffmpeg` on the host.

The screen alone would not say much: the tests press go-sing's buttons through its
test endpoint, and most of what they check is a process and not a window. So a
recorded run keeps a strip along the top of the VM's screen, which reads like

```
00:17:16  test: press the stop button  |  go-sing.exe 8112 · sing-box.exe 1348 admin, in another client · sing-box.exe 8988 admin, ended (0)
```

It holds the VM's time, the last thing that the test did, and every `go-sing.exe`
and `sing-box.exe` that ran since the test began, with its process ID. `admin`
marks a process with administrator rights, `in <folder>` a sing-box that is not the
one of the go-sing under test, and `ended (<exit code>)` a process that is gone.
When the strip is too short for all of them, those that ended first become `…`.
The strip looks for processes forty times a second, so one that lives shorter than
that can be missing from it, and it lists those two names only: the trial run of a
build that go-sing has just downloaded is a `sing-box.new.exe` and is not on it.
Windows shows its elevation prompt on a desktop of its own, where the strip is
not.

The picture is of the moment that the test is about, where the test names one
(`scenario.picture`), and of the test's end otherwise. A failed test whose picture
was already taken gets a second one, `<test>__failed.png`. Without `-e2e.record`
only four tests keep a picture of their moment (`scenario.pictureAlways`), and the
screenshot of a failure takes its place. The film is the screen four times a
second, played at twice the speed, with its last picture held for a moment; a test
that sets up several scenarios, like the one that launches go-sing five times,
gets one film of them all. For their picture the two tests about the notification
area open its hidden icons, and go-sing's menu there, with the keyboard; they do
that in a recorded run only.

## In GitHub Actions

`.github/workflows/e2e.yml` runs the same tests in KVM machines on a Linux runner,
once for Windows 10 and once for Windows 11 (x64).

The Windows layer of Windows 10 is kept in the repository's Actions cache under
its key, so a run installs Windows 10 only when that key changes; the settings
layer is rebuilt in every run, and no running machine is saved, because a job
boots its machine only once unless a test makes a fresh one necessary. GitHub
gives a repository 10 GB of cache, which does not hold the layers of both
Windows versions, so Windows 11 is installed in every run. The step "Report the
size of the Windows layer" prints how large each layer is, compressed as the
cache stores it.

The run's page shows the summary of each job and what each of the first five
tests that failed wrote, in the order in which they ran (`summary.py --failure
<n>`): what it expected, then go-sing's log window, its standard error, the end
of `sing-box.log` and the processes. The job's summary has that whole; the
annotation, which can be read without signing in, has it cut to fit the 4096
characters that GitHub keeps of one: a part that is too long keeps its first line
and its last lines, and where there are more parts than can say anything, the
last ones are left out. The other annotations are the end of a log
(`annotate.py`). The whole log and the screenshots are in the job's uploaded
results.

A Windows that does not come up, or that stops answering, cannot be asked why. So
wherever the scripts give up waiting for it (an installation that has not
finished after 40 minutes, a boot that does not answer on SSH, a test run in
which the VM falls silent), they write into the log what the VM's screen says, as
far as `tesseract` can read it, together with the host's processor, kernel, QEMU
version and free disk space, the state that QEMU reports for the machine, the end
of what QEMU itself wrote, and whether the SSH port still answers. They keep the
picture: `build-image.sh` as `results/image-build/<target>-screen-<what>.png` and
`run.sh` as `screens/vm-does-not-answer.png`, which the workflow uploads with the
results, and `vm.sh up` as `did-not-boot.png` in the VM's folder under `run/`. An
installation is then tried once more, and the workflow shows what the first
try's screen said as a warning on the run's page. A VM whose process has ended
in the middle of a test run has no screen to read, so of that one the log gets
the end of what QEMU wrote.

A Windows image is never uploaded as a workflow artifact or a release file: unlike
the cache, those can be downloaded by other people, and Microsoft's licence does
not allow handing out copies of Windows.
