//! What the window reads straight from disk on this Mac, read over SSH when it
//! works on another machine. Everything else goes through `synca` there.

use super::*;

/// The oldest `synca` whose output this window was tested with over SSH.
pub(crate) const REMOTE: ns_ui::RemoteTool = ns_ui::RemoteTool {
    tool: "synca",
    least: "0.11.0",
    text: |text| text,
};

/// Prints the first folder of the arguments, its folders, an empty name, then
/// its files. Every name ends in NUL and hidden ones are left out.
const LIST: &str = r#"for d in "$@"; do
if [ -d "$d" ]; then
  printf "%s\0" "$d"
  cd "$d" || exit 1
  find . -mindepth 1 -maxdepth 6 -name ".*" -prune -o -type d -print0
  printf "\0"
  find . -mindepth 1 -maxdepth 6 -name ".*" -prune -o -type f -print0
  exit 0
fi
done | head -c 400000"#;

/// One size per argument and line, `-` for a file that is not there.
const SIZES: &str = r#"for f in "$@"; do
if [ -f "$f" ]; then wc -c <"$f"; else echo -; fi
done"#;

/// Shows `machine` in the main window: a new view, so nothing of the old one
/// can reach it.
pub(crate) fn open_machine(machine: Option<Machine>, window: &mut Window, cx: &mut App) {
    let title = ns_ui::window_title("Synca");
    window.set_window_title(&match &machine {
        Some(machine) => format!("{title} — {machine}"),
        None => title.to_string(),
    });
    ns_ui::replace_view(window, cx, |window, cx| {
        SyncaWindow::new_on(machine, window, cx)
    });
}

/// A skill folder: `(root, items)`, in the order `collect_tree` gives.
pub(crate) fn tree(
    machine: &Machine,
    paths: &[String],
) -> Result<(Option<String>, Vec<TreeItem>), String> {
    let args: Vec<&str> = paths.iter().map(String::as_str).collect();
    let listed = ns_ui::remote_script(machine, LIST, &args)?;
    Ok(parse_tree(&listed))
}

fn parse_tree(listed: &[u8]) -> (Option<String>, Vec<TreeItem>) {
    let text = String::from_utf8_lossy(listed);
    let mut names = text.split_terminator('\0');
    let Some(root) = names.next().filter(|root| !root.is_empty()) else {
        return (None, Vec::new());
    };
    let mut found: Vec<(Vec<&str>, bool)> = Vec::new();
    let mut dir = true;
    for name in names {
        if name.is_empty() {
            dir = false;
            continue;
        }
        let parts: Vec<&str> = name.trim_start_matches("./").split('/').collect();
        // Names come from another machine: only plain ones below the root.
        let plain = !parts.iter().any(|part| part.is_empty() || *part == "..");
        if plain && !name.contains(char::is_control) {
            found.push((parts, dir));
        }
    }
    let mut items = Vec::new();
    collect(root, &[], &found, &mut items);
    (Some(root.to_string()), items)
}

fn collect(root: &str, above: &[&str], found: &[(Vec<&str>, bool)], out: &mut Vec<TreeItem>) {
    let mut here: Vec<&(Vec<&str>, bool)> = found
        .iter()
        .filter(|(parts, _)| parts.len() == above.len() + 1 && parts.starts_with(above))
        .collect();
    here.sort_by(|a, b| b.1.cmp(&a.1).then_with(|| a.0.cmp(&b.0)));
    for (parts, dir) in here {
        if out.len() >= 80 {
            return;
        }
        out.push(TreeItem {
            name: parts[parts.len() - 1].to_string(),
            path: format!("{root}/{}", parts.join("/")),
            dir: *dir,
            depth: above.len() as u32,
        });
        if *dir {
            collect(root, parts, found, out);
        }
    }
}

/// The byte sizes of files there, in the order asked. None for one not there.
pub(crate) fn sizes(machine: &Machine, files: &[String]) -> Vec<Option<u64>> {
    let mut out = Vec::with_capacity(files.len());
    // One argument list must fit in 128 KB on Linux.
    for part in files.chunks(200) {
        let args: Vec<&str> = part.iter().map(String::as_str).collect();
        let listed = ns_ui::remote_script(machine, SIZES, &args).unwrap_or_default();
        let text = String::from_utf8_lossy(&listed);
        let mut lines = text.lines().map(|line| line.trim().parse().ok());
        out.extend(part.iter().map(|_| lines.next().flatten()));
    }
    out
}

/// [`read_preview`] of a file there.
pub(crate) fn preview(machine: &Machine, path: &str) -> String {
    const LARGE: u64 = 512 * 1024;
    match ns_ui::read_remote(machine, path, LARGE + 1) {
        Ok(bytes) if bytes.len() as u64 > LARGE => "Binary or large file.".into(),
        Ok(bytes) => shown_text(&bytes),
        Err(error) => error,
    }
}

/// The real path of a folder there, for the workspace list.
pub(crate) fn folder(machine: &Machine, typed: &str) -> Result<String, String> {
    const FIND: &str = r#"case "$1" in
"~") d=$HOME ;;
"~/"*) d="$HOME/${1#??}" ;;
/*) d=$1 ;;
*) echo "Enter an absolute folder." >&2; exit 1 ;;
esac
cd "$d" 2>/dev/null || { echo "Folder does not exist: $1" >&2; exit 1; }
pwd -P"#;
    let out = ns_ui::remote_script(machine, FIND, &[typed.trim()])
        .map_err(|error| format!("{error} ({machine})"))?;
    let path = String::from_utf8_lossy(&out)
        .trim_end_matches('\n')
        .to_string();
    if path.starts_with('/') && !path.contains(char::is_control) {
        Ok(path)
    } else {
        Err(format!(
            "{machine} answered with a path that cannot be used."
        ))
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_listing_becomes_the_same_tree_as_on_this_mac() {
        let listed =
            b"/h/s\0./b\0./a\0./a/z\0\0./SKILL.md\0./a/z/deep.md\0./a/x.md\0./../up\0./b\n\0";
        let (root, items) = parse_tree(listed);
        assert_eq!(root.as_deref(), Some("/h/s"));
        let rows: Vec<_> = items
            .iter()
            .map(|item| (item.path.as_str(), item.dir, item.depth))
            .collect();
        assert_eq!(
            rows,
            [
                ("/h/s/a", true, 0),
                ("/h/s/a/z", true, 1),
                ("/h/s/a/z/deep.md", false, 2),
                ("/h/s/a/x.md", false, 1),
                ("/h/s/b", true, 0),
                ("/h/s/SKILL.md", false, 0),
            ]
        );
        assert!(parse_tree(b"").0.is_none());
    }
}
