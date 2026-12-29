//! The window on another machine, end to end through a pretend `ssh` that runs
//! the remote command here with another HOME. No real machine is reached.

use std::fs;
use std::os::unix::fs::PermissionsExt as _;
use std::path::PathBuf;

use gpui::{Entity, TestAppContext, VisualTestContext};
use gpui_kit::component::WindowExt as _;

use crate::*;

const FAKE_SSH: &str = r#"#!/bin/sh
for last; do :; done
case " $* " in
*" -- offline "*) echo "Host key verification failed." >&2; exit 255 ;;
esac
HOME="$HOME/box" exec /bin/sh -c "$last"
"#;

/// Notes where it ran and what it was asked, and answers from canned files.
const FAKE_SYNCA: &str = r#"#!/bin/sh
echo "$(basename "$HOME") $*" >>"$FAKE_CALLS"
case "$*" in
--version) echo "synca 0.11.0" ;;
"skills list"*) [ "$(basename "$HOME")" = box ] && cat "$HOME/skills.json" || echo "[]" ;;
"mcp list"*) echo "[]" ;;
sync*--dry-run*) echo '{"dryRun":true,"scope":"user","actions":[{"kind":"symlink_skill","link":"/b","target":"/a","skill_key":"demo","agent":"claude"}],"conflicts":[]}' ;;
*) echo '{}' ;;
esac
"#;

const SKILLS: &str = r#"[{"key":"demo","display_name":"demo","description":"d","scope":"user","presence":[{"agent":"claude","path":"/nowhere/demo","is_symlink":false,"symlink_target":null,"content_hash":"x"}],"mismatch":false,"origin":"local","source":null,"source_type":null}]"#;

fn settle(cx: &mut VisualTestContext) {
    for _ in 0..4 {
        cx.executor()
            .advance_clock(std::time::Duration::from_millis(400));
        cx.run_until_parked();
    }
}

fn fake_home() -> PathBuf {
    let home = std::env::temp_dir().join(format!("synca-remote-{}", std::process::id()));
    let _ = fs::remove_dir_all(&home);
    let bin = home.join(".local/bin");
    fs::create_dir_all(&bin).unwrap();
    fs::create_dir_all(home.join("box/.local/bin")).unwrap();
    fs::write(home.join("box/skills.json"), SKILLS).unwrap();
    for (name, text) in [
        (".local/bin/ssh", FAKE_SSH),
        (".local/bin/synca", FAKE_SYNCA),
        ("box/.local/bin/synca", FAKE_SYNCA),
        // No preference is read from or written to this machine.
        (".local/bin/defaults", "#!/bin/sh\nexit 1\n"),
    ] {
        fs::write(home.join(name), text).unwrap();
        fs::set_permissions(home.join(name), fs::Permissions::from_mode(0o755)).unwrap();
    }
    let path = std::env::var("PATH").unwrap_or_default();
    // SAFETY: the only test of this binary that starts a command.
    unsafe {
        std::env::set_var("HOME", &home);
        std::env::set_var("PATH", format!("{}:{path}", bin.display()));
        std::env::set_var("NS_SSH", bin.join("ssh"));
        std::env::set_var("NS_MACHINES_FILE", home.join("machines.json"));
        std::env::set_var("FAKE_CALLS", home.join("calls"));
    }
    home
}

#[gpui::test]
fn another_machine_is_read_and_changed_through_its_own_synca(cx: &mut TestAppContext) {
    let home = fake_home();
    cx.update(gpui_kit::init);
    let task = cx.update(|cx| ns_ui::open_main_window("Synca", cx, SyncaWindow::new));
    cx.run_until_parked();
    let (window, app) = cx.foreground_executor().block_test(task).expect("window");
    let here = cx.read_entity(&app, |app, _| app.view.clone());
    let cx = VisualTestContext::from_window(window, cx).into_mut();
    settle(cx);
    let pick = |view: &Entity<SyncaWindow>, name: &str, cx: &mut VisualTestContext| {
        let machine = Machine::parse(name).unwrap();
        view.update(cx, |view, cx| {
            view.machines
                .update(cx, |picker, cx| picker.pick(Some(machine), cx));
        });
        settle(cx);
    };
    let calls = || fs::read_to_string(home.join("calls")).unwrap_or_default();

    // An unknown host key stops it before anything runs there.
    pick(&here, "offline", cx);
    assert_eq!(app.read_with(cx, |app, _| app.view.clone()), here);
    assert!(!calls().contains("box "));
    cx.update(|window, cx| window.close_all_dialogs(cx));

    pick(&here, "box", cx);
    let there = app.read_with(cx, |app, _| app.view.clone());
    assert_ne!(there, here);
    assert_eq!(there.read_with(cx, |view, _| view.entries.len()), 1);

    // A sync is planned there, and applied there only after the yes.
    fs::write(home.join("calls"), "").unwrap();
    there.update(cx, |view, cx| {
        view.plan_sync(engine::Target::Skills, None, cx)
    });
    settle(cx);
    assert!(there.read_with(cx, |view, _| view.plan.is_some()));
    let asked = calls();
    assert!(asked.contains("box sync skills"), "{asked}");
    assert!(
        asked.lines().all(|line| line.contains("--dry-run")),
        "{asked}"
    );
    // A plan asked for meanwhile ends first. The machine still cannot change
    // under the command that writes.
    there.update(cx, |view, cx| {
        view.apply_plan(cx);
        view.plan_sync(engine::Target::Skills, None, cx);
        assert!(!view.may_leave(cx));
    });
    settle(cx);
    assert!(there.update(cx, |view, cx| view.may_leave(cx)));
    let applied = calls();
    assert!(
        applied
            .lines()
            .any(|line| line.starts_with("box sync skills") && !line.contains("--dry-run")),
        "{applied}"
    );
    // Not one command of the other view ran on this Mac.
    assert!(
        applied.lines().all(|line| line.starts_with("box ")),
        "{applied}"
    );
    let _ = fs::remove_dir_all(home);
}
