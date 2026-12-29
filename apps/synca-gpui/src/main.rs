//! Synca's window. Inventory, scope, projects, plans, and settings all call
//! the synca CLI. Nothing here rewrites a skill or an MCP config itself.

#[cfg(test)]
mod bench;
mod browser;
mod detail;
mod engine;
mod mcp_registry;
mod panes;
#[cfg(feature = "devtools")]
mod perf;
mod providers;
mod registry;
mod remote;
#[cfg(test)]
mod remote_tests;
mod view;

use engine::{Conflict, Policy, Scope, Target, format_tokens};
use std::collections::{BTreeSet, HashMap};
use std::rc::Rc;
use std::time::Duration;

#[cfg(feature = "devtools")]
use gpui::px;
use gpui::{
    App, AppContext as _, Context, Entity, FocusHandle, KeyBinding, Menu, MenuItem, ScrollHandle,
    SharedString, Subscription, Window,
};
#[cfg(test)]
use gpui::{IntoElement, ParentElement as _, Render, Styled as _, div};
use gpui_kit::component::input::{InputEvent, InputState, TextareaState};
use gpui_kit::component::resizable::{ResizablePanelEvent, ResizableState};
use gpui_kit::component::tree::{TreeItem as Node, TreeState};
use ns_ui::{
    Machine, SIDEBAR_INSET, SIDEBAR_ROW_H, SIDEBAR_SECTION_H, SidebarKey, on_machine,
    sidebar_reveal, sidebar_step,
};
use serde::Deserialize;

gpui::actions!(
    synca,
    [
        ToggleActivity,
        ToggleSettings,
        InstallSkillTab,
        InstallMcpTab,
        InstallRegistryTab,
        InstallMcpRegistryTab
    ]
);

#[derive(Clone, Copy, PartialEq, Eq)]
enum SkillSourceKind {
    Local,
    Remote,
    SkillsSh,
    Json,
}

#[derive(Clone, Copy, PartialEq, Eq)]
enum McpTransportKind {
    Stdio,
    Http,
    Sse,
    Json,
}

/// The tabs of the one Install dialog. Each keeps its own form fields, so
/// switching never clears what was typed.
#[derive(Clone, Copy, PartialEq, Eq, Debug)]
enum InstallTab {
    Skill,
    Mcp,
    Registry,
    McpRegistry,
}

impl InstallTab {
    #[cfg_attr(not(feature = "devtools"), allow(dead_code))]
    fn key(self) -> &'static str {
        match self {
            InstallTab::Skill => "skill",
            InstallTab::Mcp => "mcp",
            InstallTab::Registry => "registry",
            InstallTab::McpRegistry => "mcp-registry",
        }
    }

    /// Unknown keys fall back to the Skill tab.
    #[cfg_attr(not(feature = "devtools"), allow(dead_code))]
    fn from_key(key: &str) -> Self {
        match key {
            "mcp" => InstallTab::Mcp,
            "registry" => InstallTab::Registry,
            "mcp-registry" => InstallTab::McpRegistry,
            _ => InstallTab::Skill,
        }
    }

    fn detail(self) -> &'static str {
        match self {
            InstallTab::Skill => "Choose a local or remote source, then preview the dry-run.",
            InstallTab::Mcp => "Define a connection, then preview the config.",
            InstallTab::Registry => "Find skills on skills.sh, then preview the install.",
            InstallTab::McpRegistry => {
                "Find servers in the Official MCP Registry, then preview the install."
            }
        }
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum Kind {
    Skill,
    Mcp,
}

#[derive(Clone, Copy, PartialEq, Eq)]
#[cfg_attr(not(feature = "devtools"), allow(dead_code))]
enum Route {
    List,
    Plan,
    Update,
}

#[derive(Clone, Copy, PartialEq, Eq)]
enum Panel {
    Closed,
    Activity,
    Settings,
}

/// What the editor column shows. A plan is a dialog over this page, never the page.
#[derive(Clone, Copy, PartialEq, Eq, Debug)]
enum MainPage {
    Detail,
    Activity,
    Settings,
    Update,
}

fn main_page(panel: Panel, route: Route) -> MainPage {
    match panel {
        Panel::Activity => MainPage::Activity,
        Panel::Settings => MainPage::Settings,
        Panel::Closed => match route {
            Route::Update => MainPage::Update,
            Route::List | Route::Plan => MainPage::Detail,
        },
    }
}

enum Pending {
    /// Delete the canonical copy and every agent link. The app has no partial
    /// remove, so this variant carries no agent list.
    Remove {
        keys: Vec<String>,
        kind: Kind,
    },
    /// Apply one sync per key in a single background run.
    SyncMany {
        target: Target,
        keys: Vec<String>,
    },
    /// Sync every skill and MCP in one `synca sync all` run.
    SyncAll,
    ClearProvider(String),
    InstallUpdate,
    ClearActivity,
}

/// The confirmation a destructive action waits on.
#[derive(Clone)]
struct Ask {
    title: String,
    message: String,
    confirm: String,
}

/// A text field a command or a picker fills from outside the keyboard.
#[derive(Clone, Copy, PartialEq, Eq)]
enum Field {
    Source,
    Name,
    Command,
    Url,
    Env,
    Headers,
    Config,
    Query,
    Registry,
    McpRegistry,
    Providers,
}

enum Apply {
    Sync {
        target: Target,
        key: Option<String>,
    },
    Install(String),
    /// A skills.sh install, `owner/repo@skill`.
    Registry(String),
    /// Update the named skills, or every remote skill when empty.
    Update(Vec<String>),
    /// Re-run `mcp update` for the named servers.
    UpdateMcp(Vec<String>),
    /// Reinstall every remote skill the lock file records.
    Restore,
    AddMcp {
        name: String,
        transport: String,
        command: String,
        url: String,
        env: Vec<(String, String)>,
        headers: Vec<(String, String)>,
        enabled: bool,
    },
}

/// One agent the entry is installed for. `synced` is `None` when the CLI gave
/// no hub hash to compare against, so the UI shows unknown instead of drift.
#[derive(Clone)]
struct AgentLink {
    agent: String,
    path: String,
    synced: Option<bool>,
}

#[derive(Clone)]
struct Entry {
    kind: Kind,
    key: String,
    title: String,
    description: String,
    paths: Vec<String>,
    links: Vec<AgentLink>,
    /// Linked agents whose copy matches the hub; `None` when unknown.
    synced: Option<usize>,
    /// Estimated tokens: `SKILL.md` bytes / 4 for a skill, the server's JSON
    /// bytes / 4 for an MCP entry — replaced by a live probe measurement for
    /// MCP rows that have one.
    tokens: Option<usize>,
    /// When a probe measured an MCP's tokens, and why it failed. Both `None`
    /// for skills and unprobed MCPs; a failed probe keeps the estimate.
    probed_at: Option<String>,
    probe_error: Option<String>,
    mismatch: bool,
    /// Where the entry came from: a skill's lock file, or for MCP the registry
    /// origin recorded at install. `None` fields mean local and unrecorded.
    origin: engine::Origin,
    /// The lock file's source (`owner/repo`, registry name) and its type.
    source: Option<String>,
    source_type: Option<String>,
    /// The recorded registry version; MCP only.
    source_version: Option<String>,
    /// What the server runs: transport, endpoint, env/header names. MCP only.
    server: Option<ServerSpec>,
}

/// The preferred presence's normalized config of an MCP entry, for the detail
/// pane's Server section.
#[derive(Clone, Debug, Default)]
struct ServerSpec {
    transport: Option<String>,
    /// The URL, or the command with its arguments.
    endpoint: Option<String>,
    enabled: Option<bool>,
    env_keys: Vec<String>,
    header_keys: Vec<String>,
}

/// What a list or a plan was made for: the scope, its workspace, and the
/// providers switched off. A command built for one place must not run in another.
#[derive(Clone, PartialEq)]
struct Place {
    scope: Scope,
    dir: Option<String>,
    disabled: Vec<String>,
}

struct PlanView {
    place: Place,
    title: String,
    output: String,
    /// The plan's `notes` lines, such as `up to date: x`.
    notes: Vec<String>,
    conflicts: Vec<Conflict>,
    chips: Vec<(String, usize)>,
    apply: Apply,
}

const PLAN_MOVED: &str =
    "The scope or the enabled providers changed after this plan was asked for. Preview it again.";

/// Quiet period after a keystroke before the sidebar refilters.
const QUERY_DEBOUNCE_MS: u64 = 130;

/// Quiet period after the sidebar edge stops moving before the width is saved.
const SIDEBAR_SAVE_MS: u64 = 250;

/// Sidebar rows built above and below the viewport, so a fast scroll never
/// shows a gap while the next frame catches up.
const ROW_OVERSCAN: f32 = 96.;

/// Column header under a section that has rows. An empty section skips it.
const TABLE_HEAD_H: f32 = 22.;
/// Fixed metric columns so the header and every row share one grid.
/// The row icon column.
const ICON_W: f32 = 24.;
const COL_ORIGIN_W: f32 = 40.;
const COL_DOT_W: f32 = 8.;
const COL_SYNC_W: f32 = 36.;
const COL_TOKEN_W: f32 = 52.;
/// The least room a name keeps before a column gives way.
const NAME_MIN_W: f32 = 90.;

/// The optional columns a list of one width has room for. The detail pane shows
/// the origin and the tokens too, so they go before the name does.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
struct ListColumns {
    origin: bool,
    tokens: bool,
}

fn list_columns(width: f32) -> ListColumns {
    let row = 2. * SIDEBAR_INSET + 2. * 8. + 16. + 2. * 8.;
    let name = width - row - (COL_DOT_W + COL_SYNC_W + 8.);
    let tokens = name - (COL_TOKEN_W + 8.) >= NAME_MIN_W;
    let origin = tokens && name - (COL_TOKEN_W + 8.) - (COL_ORIGIN_W + 8.) >= NAME_MIN_W;
    ListColumns { origin, tokens }
}

/// Which column the sidebar table is ordered by. `None` keeps load order.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Default)]
enum SortColumn {
    #[default]
    None,
    Name,
    Origin,
    Sync,
    Tokens,
}

/// Header sort. Clicking a column sets it ascending, then descending, then off.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Default)]
struct ListSort {
    column: SortColumn,
    ascending: bool,
}

/// Everything the sidebar derives from the loaded entries and the search, so
/// a plain repaint never refilters or reformats the inventory.
///
/// The per-entry half (search keys, row strings, kind, mismatch) is rebuilt
/// only when `entries` is replaced; the groups are rebuilt when the query
/// moves. Every mutation of those inputs runs
/// [`SyncaWindow::refresh_inventory`], which skips the halves whose inputs
/// did not change.
#[derive(Default)]
struct InventoryCache {
    /// Generation of `entries` the per-entry half was built from.
    entries_gen: u64,
    /// Trimmed, lowercased query the groups were filtered with.
    query_key: String,
    /// Matching entry indexes per kind, in sidebar order.
    skills: Vec<usize>,
    mcps: Vec<usize>,
    skills_note: Option<SharedString>,
    mcps_note: Option<SharedString>,
    /// Per-entry title and key, lowercased once per load.
    titles_lc: Vec<String>,
    keys_lc: Vec<String>,
    kind: Vec<Kind>,
    mismatch: Vec<bool>,
    /// "row-{index}", the row's element id.
    ids: Vec<SharedString>,
    titles: Vec<SharedString>,
    meta: Vec<SharedString>,
    status: Vec<SharedString>,
    /// Right-aligned row pair: synced-agent counter, then token estimate.
    counts: Vec<(SharedString, SharedString)>,
    /// The origin badge and its tooltip; `None` for MCP rows.
    origin: Vec<Option<(engine::Origin, SharedString)>>,
    /// Sort keys, parallel to `entries`. Missing values sort last.
    synced_n: Vec<Option<usize>>,
    tokens_n: Vec<Option<usize>>,
    origins_n: Vec<Option<engine::Origin>>,
    /// The order each group was last arranged with.
    skill_sort: ListSort,
    mcp_sort: ListSort,
    /// Estimated tokens of the rows each group is showing.
    skills_tokens: Option<usize>,
    mcps_tokens: Option<usize>,
}

impl InventoryCache {
    fn prepare_search(entries: &[Entry]) -> (Vec<String>, Vec<String>) {
        (
            entries
                .iter()
                .map(|entry| entry.title.to_lowercase())
                .collect(),
            entries
                .iter()
                .map(|entry| entry.key.to_lowercase())
                .collect(),
        )
    }

    /// Rebuilds the per-entry half once per loaded inventory.
    fn rebuild_entries(&mut self, entries: &[Entry]) {
        (self.titles_lc, self.keys_lc) = Self::prepare_search(entries);
        self.kind = entries.iter().map(|entry| entry.kind).collect();
        self.mismatch = entries.iter().map(|entry| entry.mismatch).collect();
        self.ids = entries
            .iter()
            .enumerate()
            .map(|(index, _)| SharedString::from(format!("row-{index}")))
            .collect();
        self.titles = entries
            .iter()
            .map(|entry| SharedString::from(entry.title.clone()))
            .collect();
        self.status = entries
            .iter()
            .map(|entry| {
                SharedString::from(if entry.mismatch {
                    "Out of sync"
                } else {
                    "In sync"
                })
            })
            .collect();
        self.meta = entries
            .iter()
            .map(|entry| {
                inventory_row_meta(
                    entry,
                    if entry.mismatch {
                        "Out of sync"
                    } else {
                        "In sync"
                    },
                )
            })
            .collect();
        self.counts = entries
            .iter()
            .map(|entry| (entry_sync_label(entry), entry_tokens_label(entry)))
            .collect();
        self.origin = entries
            .iter()
            .map(|entry| {
                let tip = match entry.kind {
                    Kind::Skill => engine::origin_tip(
                        entry.origin,
                        entry.source.as_deref(),
                        entry.source_type.as_deref(),
                    ),
                    Kind::Mcp => engine::mcp_origin_tip(
                        entry.origin,
                        entry.source.as_deref(),
                        entry.source_type.as_deref(),
                        entry.source_version.as_deref(),
                    ),
                };
                Some((entry.origin, SharedString::from(tip)))
            })
            .collect();
        self.synced_n = entries.iter().map(|entry| entry.synced).collect();
        self.tokens_n = entries.iter().map(|entry| entry.tokens).collect();
        self.origins_n = entries.iter().map(|entry| Some(entry.origin)).collect();
    }

    /// Rebuilds both groups for `needle` (trimmed, lowercased) in one pass.
    fn refilter(&mut self, needle: &str) {
        self.query_key = needle.to_string();
        self.skills.clear();
        self.mcps.clear();
        let mut skills_stale = 0;
        let mut mcps_stale = 0;
        for (index, title) in self.titles_lc.iter().enumerate() {
            if !title.contains(needle) && !self.keys_lc[index].contains(needle) {
                continue;
            }
            if self.mismatch[index] {
                match self.kind[index] {
                    Kind::Skill => skills_stale += 1,
                    Kind::Mcp => mcps_stale += 1,
                }
            }
            match self.kind[index] {
                Kind::Skill => self.skills.push(index),
                Kind::Mcp => self.mcps.push(index),
            }
        }
        self.skills_note = stale_note(skills_stale);
        self.mcps_note = stale_note(mcps_stale);
        self.sort_groups();
        self.skills_tokens = sum_tokens(&self.skills, &self.tokens_n);
        self.mcps_tokens = sum_tokens(&self.mcps, &self.tokens_n);
    }

    /// Reorders each group by its own [`ListSort`]. `None` leaves load order.
    fn sort_groups(&mut self) {
        sort_indexes(
            &mut self.skills,
            self.skill_sort,
            &self.titles_lc,
            &self.origins_n,
            &self.synced_n,
            &self.tokens_n,
        );
        sort_indexes(
            &mut self.mcps,
            self.mcp_sort,
            &self.titles_lc,
            &self.origins_n,
            &self.synced_n,
            &self.tokens_n,
        );
    }

    /// Entry indexes in sidebar order: skills, then MCP.
    fn visible(&self) -> Vec<usize> {
        self.skills.iter().chain(&self.mcps).copied().collect()
    }

    /// Points from the top of the list content to the row for `target`.
    fn row_top(&self, target: usize) -> f32 {
        let mut prior = Vec::new();
        for rows in [&self.skills, &self.mcps] {
            if let Some(pos) = rows.iter().position(|index| *index == target) {
                return rows_origin(&prior, rows.len()) + pos as f32 * SIDEBAR_ROW_H;
            }
            prior.push(rows.len());
        }
        prior.into_iter().map(group_span).sum()
    }
}

/// Height of one section, including its column header when it has rows.
fn group_span(len: usize) -> f32 {
    SIDEBAR_SECTION_H
        + if len == 0 {
            SIDEBAR_ROW_H
        } else {
            TABLE_HEAD_H + len as f32 * SIDEBAR_ROW_H
        }
}

/// Y of the first data row in a group, after `prior` groups.
fn rows_origin(prior: &[usize], len: usize) -> f32 {
    let mut y: f32 = prior.iter().copied().map(group_span).sum();
    y += SIDEBAR_SECTION_H;
    if len > 0 {
        y += TABLE_HEAD_H;
    }
    y
}

fn sort_indexes(
    indexes: &mut [usize],
    sort: ListSort,
    titles: &[String],
    origins: &[Option<engine::Origin>],
    synced: &[Option<usize>],
    tokens: &[Option<usize>],
) {
    if sort.column == SortColumn::None {
        return;
    }
    indexes.sort_by(|&left, &right| {
        let ord = match sort.column {
            SortColumn::None => std::cmp::Ordering::Equal,
            SortColumn::Name => cmp_ord(&titles[left], &titles[right], sort.ascending),
            SortColumn::Origin => cmp_missing_last(
                origins[left].map(origin_rank),
                origins[right].map(origin_rank),
                sort.ascending,
            ),
            SortColumn::Sync => cmp_missing_last(synced[left], synced[right], sort.ascending),
            SortColumn::Tokens => cmp_missing_last(tokens[left], tokens[right], sort.ascending),
        };
        ord.then(left.cmp(&right))
    });
}

/// The sort order of an origin: local first, remote second, so the default
/// click reads alphabetically.
fn origin_rank(origin: engine::Origin) -> u8 {
    match origin {
        engine::Origin::Local => 0,
        engine::Origin::Remote => 1,
    }
}

fn cmp_ord<T: Ord>(left: &T, right: &T, ascending: bool) -> std::cmp::Ordering {
    if ascending {
        left.cmp(right)
    } else {
        right.cmp(left)
    }
}

/// `None` stays after every value, in both directions.
fn cmp_missing_last<T: Ord>(
    left: Option<T>,
    right: Option<T>,
    ascending: bool,
) -> std::cmp::Ordering {
    match (left, right) {
        (None, None) => std::cmp::Ordering::Equal,
        (None, Some(_)) => std::cmp::Ordering::Greater,
        (Some(_), None) => std::cmp::Ordering::Less,
        (Some(left), Some(right)) => cmp_ord(&left, &right, ascending),
    }
}

fn sum_tokens(indexes: &[usize], tokens: &[Option<usize>]) -> Option<usize> {
    let mut sum = 0usize;
    let mut any = false;
    for &index in indexes {
        if let Some(count) = tokens.get(index).copied().flatten() {
            sum = sum.saturating_add(count);
            any = true;
        }
    }
    any.then_some(sum)
}

fn stale_note(stale: usize) -> Option<SharedString> {
    (stale > 0).then(|| {
        if stale == 1 {
            SharedString::from("1 out of sync")
        } else {
            SharedString::from(format!("{stale} out of sync"))
        }
    })
}

/// A pre-lowercased "title\nkey" against a trimmed, lowercased needle. The
/// separator keeps a needle with a newline of its own from matching across
/// the title/key boundary.
/// The selected skill's folder, collected once per selection: the tree, the tree, the
/// file shown until the user picks one, and that file's preview. Keyed by
/// `(entries generation, selected index)`, so a repaint reuses it and a
/// selection change or reload rebuilds it.
struct SkillFilesCache {
    key: (u64, usize),
    /// The installed directory the tree came from; `None` when the entry has none.
    root: Option<String>,
    items: Vec<TreeItem>,
    /// The file `chosen_file` shows for an empty `file_path`, and its preview.
    default_open: String,
    default_preview: String,
}

impl SkillFilesCache {
    fn empty() -> Self {
        Self {
            key: (u64::MAX, usize::MAX),
            root: None,
            items: Vec::new(),
            default_open: String::new(),
            default_preview: String::new(),
        }
    }

    /// Probes the entry's paths for an installed directory and collects it.
    fn collect(paths: &[String], key: (u64, usize)) -> Self {
        let root = paths
            .iter()
            .find(|path| std::path::Path::new(path.as_str()).is_dir())
            .cloned();
        let mut items = Vec::new();
        if let Some(dir) = root.as_deref() {
            collect_tree(std::path::Path::new(dir), 0, &mut items);
        }
        Self::with(key, root, items, read_preview)
    }

    fn with(
        key: (u64, usize),
        root: Option<String>,
        items: Vec<TreeItem>,
        read: impl Fn(&str) -> String,
    ) -> Self {
        let default_open = root
            .as_deref()
            .map(|dir| chosen_file(dir, "", &items))
            .unwrap_or_default();
        let default_preview = if default_open.is_empty() {
            String::new()
        } else {
            read(&default_open)
        };
        Self {
            key,
            root,
            items,
            default_open,
            default_preview,
        }
    }
}

struct SyncaWindow {
    /// The machine this window works on, for its whole life. None is this Mac.
    machine: Option<Machine>,
    machines: Entity<ns_ui::MachinePicker>,
    entries: Vec<Entry>,
    /// Bumped every time `entries` is replaced, so the caches notice.
    entries_gen: u64,
    /// Sidebar groups, notes and row strings; see [`InventoryCache`].
    inventory: InventoryCache,
    /// Column sort per sidebar table. `None` keeps load order.
    skill_sort: ListSort,
    mcp_sort: ListSort,
    /// The entry generation the auto probe last ran for, so a load probes
    /// its unmeasured MCPs once.
    probed_gen: u64,
    /// The probe failures already shown, see [`probe_news`].
    probe_failures: ProbeFailures,
    /// Bumped for every query change so only the latest debounce fires.
    query_job: u64,
    /// The skill tree and default preview for the current selection.
    skill_files: Rc<SkillFilesCache>,
    /// Selected skills already collected this inventory generation, so moving
    /// back to one reuses its tree and preview instead of reading disk again.
    skill_files_cache: HashMap<(u64, usize), Rc<SkillFilesCache>>,
    /// Plan output with ANSI codes stripped, cleared when a plan loads.
    plan_clean: Option<SharedString>,
    /// Update output with ANSI codes stripped, cleared when it changes.
    update_clean: Option<SharedString>,
    selected: Option<usize>,
    /// Rows the bulk actions apply to. Always contains `selected`.
    bulk: BTreeSet<usize>,
    /// The row a shift-click range starts from.
    anchor: Option<usize>,
    route: Route,
    panel: Panel,
    scope: Scope,
    projects: Vec<String>,
    active_project: Option<String>,
    disabled: Vec<String>,
    /// Providers toggled on beyond the six the CLI syncs to; saved in
    /// defaults until the CLI learns to sync to them.
    enabled: Vec<String>,
    activity: Vec<engine::LogEntry>,
    activity_limit: usize,
    activity_open: Option<i64>,
    onboarding: Option<InstallTab>,
    /// A keystroke a dev command asked for; sent from the next render, which
    /// has the window.
    #[cfg(feature = "devtools")]
    dev_key: Option<String>,
    /// A pointer drag a dev command asked for, in window points. Sent from the
    /// next render, the same way `dev_key` is. Down, a few moves with the button
    /// held, then up.
    #[cfg(feature = "devtools")]
    dev_drag: Option<(f32, f32, f32, f32)>,
    /// A pointer move, click or wheel a dev command asked for.
    #[cfg(feature = "devtools")]
    dev_pointer: Option<(Pointer, f32, f32)>,
    plan: Option<PlanView>,
    file_preview: String,
    file_path: String,
    /// Native scroll of the file preview inside the fixed FILES section.
    file_scroll: ScrollHandle,
    /// Kit's file tree of the selected skill.
    tree: Entity<TreeState>,
    _tree_sub: Subscription,
    detail_scroll: ScrollHandle,
    /// Failures stay on screen until closed; successes become notifications.
    failures: Vec<SharedString>,
    notes: Vec<SharedString>,
    /// Field texts waiting for a window to be written into their input.
    writes: Vec<(Field, String)>,
    dialogs_shown: Vec<view::Dialog>,
    /// The Install tab drawn last, to notice a switch.
    tab_shown: Option<InstallTab>,
    /// The list and detail split.
    split: Entity<ResizableState>,
    _split_sub: Subscription,
    source: String,
    skill_source_kind: SkillSourceKind,
    mcp_name: String,
    mcp_transport: String,
    mcp_transport_kind: McpTransportKind,
    mcp_command: String,
    mcp_url: String,
    /// Multiline `KEY=VALUE` lines for the install form.
    mcp_env: String,
    mcp_headers: String,
    mcp_enabled: bool,
    /// Kit owns the caret, selection and undo history of every field; the
    /// subscriptions mirror each value into the plain strings the CLI reads.
    source_input: Entity<InputState>,
    name_input: Entity<InputState>,
    command_input: Entity<InputState>,
    url_input: Entity<InputState>,
    mcp_env_input: Entity<TextareaState>,
    mcp_headers_input: Entity<TextareaState>,
    mcp_config: String,
    mcp_config_input: Entity<TextareaState>,
    /// Shared filter for the Skills and MCP lists in the sidebar.
    query: String,
    query_input: Entity<InputState>,
    _field_subs: Vec<Subscription>,
    ask: Option<Ask>,
    pending: Option<Pending>,
    /// A plan is being applied; Apply is off until it ends.
    applying: bool,
    /// Counts list loads. Only the newest may fill the list.
    load_job: u64,
    /// Light appearance instead of dark; saved in defaults.
    light: bool,
    version: String,
    update_text: String,
    update_url: String,
    update_ready: bool,
    status: String,
    busy: bool,
    /// Arrow keys move the sidebar selection while this handle is focused.
    list_focus: FocusHandle,
    list_scroll: ScrollHandle,
    /// The Registry tab of the Install dialog.
    registry: registry::RegistryState,
    registry_input: Entity<InputState>,
    /// The MCP Registry tab of the Install dialog.
    mcp_registry: mcp_registry::McpRegistryState,
    mcp_registry_input: Entity<InputState>,
    /// Settings → Providers.
    providers: providers::ProvidersState,
    providers_input: Entity<InputState>,
    /// Sidebar width the drag edge changes, persisted in defaults.
    sidebar_width: f32,
    /// Bumped for every width change so only the latest save fires.
    sidebar_job: u64,
    /// Commands that can change files and still run. Another machine waits.
    changing: usize,
}

impl SyncaWindow {
    fn new(window: &mut Window, cx: &mut Context<Self>) -> Self {
        Self::new_on(None, window, cx)
    }

    fn new_on(machine: Option<Machine>, window: &mut Window, cx: &mut Context<Self>) -> Self {
        let this = cx.weak_entity();
        let picker = ns_ui::MachinePicker::new(remote::REMOTE, machine.clone(), window, {
            move |machine, window, cx| {
                if this.update(cx, Self::may_leave).unwrap_or(false) {
                    remote::open_machine(machine, window, cx);
                }
            }
        });
        let (projects, active_project) = engine::projects(machine.as_ref());
        let line = |placeholder: &'static str, window: &mut Window, cx: &mut Context<Self>| {
            cx.new(|cx| InputState::new(window, cx).placeholder(placeholder))
        };
        let area = |placeholder: &'static str,
                    rows: usize,
                    window: &mut Window,
                    cx: &mut Context<Self>| {
            cx.new(|cx| {
                TextareaState::new(window, cx)
                    .auto_grow(rows, 12)
                    .placeholder(placeholder)
            })
        };
        let source_input = line("/path/to/skill", window, cx);
        let name_input = line("server name", window, cx);
        let command_input = line("command", window, cx);
        let url_input = line("https://…", window, cx);
        let mcp_env_input = area("API_KEY=…\nLOG_LEVEL=debug", 3, window, cx);
        let mcp_headers_input = area("Authorization=Bearer …\nX-Api-Key=…", 3, window, cx);
        let mcp_config_input = area(
            r#"{"name":"server","transport":"http","url":"https://..."}"#,
            5,
            window,
            cx,
        );
        let query_input = line("Search skills and MCP", window, cx);
        let registry_input = line("Search skills.sh, or type owner/repo", window, cx);
        let mcp_registry_input = line("Search the Official MCP Registry", window, cx);
        let providers_input = line("Filter providers", window, cx);

        let mut _field_subs = Vec::new();
        for (field, input) in [
            (Field::Source, &source_input),
            (Field::Name, &name_input),
            (Field::Command, &command_input),
            (Field::Url, &url_input),
            (Field::Query, &query_input),
            (Field::Registry, &registry_input),
            (Field::McpRegistry, &mcp_registry_input),
            (Field::Providers, &providers_input),
        ] {
            _field_subs.push(cx.subscribe_in(
                input,
                window,
                move |this, state, event: &InputEvent, _, cx| {
                    let text = || state.read(cx).value().to_string();
                    match event {
                        InputEvent::Change => {
                            let text = text();
                            this.field_typed(field, text, cx);
                        }
                        InputEvent::PressEnter { .. } => {
                            let text = text();
                            this.field_submitted(field, text, cx);
                        }
                        _ => {}
                    }
                },
            ));
        }
        for (field, input) in [
            (Field::Env, &mcp_env_input),
            (Field::Headers, &mcp_headers_input),
            (Field::Config, &mcp_config_input),
        ] {
            _field_subs.push(cx.subscribe_in(
                input,
                window,
                move |this, state, event: &InputEvent, _, cx| {
                    if matches!(event, InputEvent::Change) {
                        let text = state.read(cx).value().to_string();
                        this.field_typed(field, text, cx);
                    }
                },
            ));
        }
        let tree = cx.new(|cx| TreeState::new(cx));
        let _tree_sub = cx.observe(&tree, |this, tree, cx| {
            let Some(path) = tree
                .read(cx)
                .selected_item()
                .filter(|item| !item.is_folder())
                .map(|item| item.id.to_string())
            else {
                return;
            };
            if path != this.file_path {
                if let Some(machine) = this.machine.clone() {
                    this.file_preview = LOADING.into();
                    this.read_remote_file(machine, path.clone(), cx);
                } else {
                    this.file_preview = read_preview(&path);
                }
                this.file_path = path;
                this.file_scroll = ScrollHandle::new();
                cx.notify();
            }
        });
        let (split, _split_sub) = Self::new_split(cx);
        let mut window_state = Self {
            machines: cx.new(|_| picker),
            entries: Vec::new(),
            entries_gen: 0,
            inventory: InventoryCache::default(),
            skill_sort: ListSort::default(),
            mcp_sort: ListSort::default(),
            probed_gen: 0,
            probe_failures: ProbeFailures::new(),
            query_job: 0,
            skill_files: Rc::new(SkillFilesCache::empty()),
            skill_files_cache: HashMap::new(),
            plan_clean: None,
            update_clean: None,
            selected: None,
            bulk: BTreeSet::new(),
            anchor: None,
            route: Route::List,
            panel: stored_panel(),
            scope: Scope::User,
            projects,
            active_project,
            disabled: engine::disabled_providers(machine.as_ref()),
            enabled: engine::enabled_providers(machine.as_ref()),
            activity: Vec::new(),
            activity_limit: 40,
            activity_open: None,
            onboarding: None,
            #[cfg(feature = "devtools")]
            dev_key: None,
            #[cfg(feature = "devtools")]
            dev_drag: None,
            #[cfg(feature = "devtools")]
            dev_pointer: None,
            plan: None,
            file_preview: String::new(),
            file_path: String::new(),
            file_scroll: ScrollHandle::new(),
            tree,
            _tree_sub,
            detail_scroll: ns_ui::body_scroll(),
            failures: Vec::new(),
            notes: Vec::new(),
            writes: Vec::new(),
            dialogs_shown: Vec::new(),
            tab_shown: None,
            split,
            _split_sub,
            source: String::new(),
            skill_source_kind: SkillSourceKind::Local,
            mcp_name: String::new(),
            mcp_transport: "stdio".into(),
            mcp_transport_kind: McpTransportKind::Stdio,
            mcp_command: String::new(),
            mcp_url: String::new(),
            mcp_env: String::new(),
            mcp_headers: String::new(),
            mcp_enabled: true,
            source_input,
            name_input,
            command_input,
            url_input,
            mcp_env_input,
            mcp_headers_input,
            mcp_config: String::new(),
            mcp_config_input,
            query: String::new(),
            query_input,
            _field_subs,
            ask: None,
            light: engine::read_flag("synca.light"),
            pending: None,
            applying: false,
            load_job: 0,
            version: String::new(),
            update_text: String::new(),
            update_url: String::new(),
            update_ready: false,
            status: "Loading".into(),
            busy: true,
            list_focus: cx.focus_handle().tab_stop(true),
            list_scroll: ScrollHandle::new(),
            registry: registry::RegistryState::new(),
            registry_input,
            mcp_registry: mcp_registry::McpRegistryState::new(),
            mcp_registry_input,
            providers: providers::ProvidersState::new(),
            providers_input,
            sidebar_width: engine::sidebar_width(),
            sidebar_job: 0,
            changing: 0,
            machine,
        };
        ns_ui::set_light(window_state.light);
        ns_ui::apply_kit_theme(window_state.light, cx);
        window_state.reload(cx);
        window_state.load_activity();
        window_state.install_menus(cx);
        let asked = window_state.machine.clone();
        cx.spawn(async move |this, cx| {
            let version = cx
                .background_spawn(async move {
                    let result = ns_ui::run_tool_on(asked.as_ref(), "synca", &["--version".into()]);
                    // A missing or failing CLI must not put its error text in the status bar.
                    if result.ok {
                        result
                            .text()
                            .lines()
                            .next()
                            .unwrap_or_default()
                            .trim()
                            .to_string()
                    } else {
                        String::new()
                    }
                })
                .await;
            this.update(cx, |this, cx| {
                this.version = version;
                cx.notify();
            })
            .ok();
        })
        .detach();
        window_state
    }

    /// Another machine may open unless a command that changes files runs: its
    /// result would have nowhere to go.
    fn may_leave(&mut self, cx: &mut Context<Self>) -> bool {
        if self.changing > 0 {
            self.fail("Wait for the running command, then switch.", cx);
        }
        self.changing == 0
    }

    /// Fills the preview when the file is still the one on screen.
    fn read_remote_file(&mut self, machine: Machine, path: String, cx: &mut Context<Self>) {
        cx.spawn(async move |this, cx| {
            let file = path.clone();
            let text = cx
                .background_spawn(async move { remote::preview(&machine, &file) })
                .await;
            this.update(cx, |this, cx| {
                if this.file_path == path {
                    this.file_preview = text;
                    cx.notify();
                }
            })
            .ok();
        })
        .detach();
    }

    /// Collects a skill's folder there. It is shown once it arrived, if that
    /// skill is still open.
    fn read_remote_files(
        &mut self,
        machine: Machine,
        paths: Vec<String>,
        key: (u64, usize),
        cx: &mut Context<Self>,
    ) {
        cx.spawn(async move |this, cx| {
            let files = cx
                .background_spawn(async move {
                    let (root, items) = remote::tree(&machine, &paths)?;
                    Ok::<_, String>(SkillFilesCache::with(key, root, items, |path| {
                        remote::preview(&machine, path)
                    }))
                })
                .await;
            this.update(cx, |this, cx| {
                match files {
                    Ok(files) => {
                        let files = Rc::new(files);
                        this.skill_files_cache.insert(key, files.clone());
                        if this.skill_files.key == key {
                            this.skill_files = files;
                            this.fill_tree(cx);
                        }
                    }
                    Err(error) => {
                        this.skill_files_cache.remove(&key);
                        this.fail(error, cx);
                    }
                }
                cx.notify();
            })
            .ok();
        })
        .detach();
    }

    fn dir(&self) -> Option<&str> {
        self.active_project.as_deref()
    }

    fn place(&self) -> Place {
        let mut disabled = self.disabled.clone();
        disabled.sort();
        Place {
            scope: self.scope,
            // The user scope ignores the workspace.
            dir: self
                .dir()
                .filter(|_| self.scope == Scope::Project)
                .map(str::to_string),
            disabled,
        }
    }

    /// Shows another scope or workspace. The rows, the selection and the plan
    /// on screen belong to the old one, and their commands name only a key.
    fn show_place(&mut self, scope: Scope, project: Option<String>, cx: &mut Context<Self>) {
        let before = self.place();
        self.scope = scope;
        self.active_project = project;
        if self.place() != before {
            self.entries.clear();
            self.entries_gen = self.entries_gen.wrapping_add(1);
            self.selected = None;
            self.bulk.clear();
            self.anchor = None;
            self.plan = None;
            self.route = Route::List;
            self.reset_file();
            self.refresh_inventory();
        }
        self.reload(cx);
    }

    /// The scope as the activity log names it.
    fn scope_log(&self) -> String {
        format!("{}{}", self.scope_name(), on_machine(self.machine.as_ref()))
    }

    /// `~` is this Mac's home, so another machine's path stays whole.
    fn shown_path(&self, path: &str) -> String {
        if self.machine.is_some() {
            path.to_string()
        } else {
            ns_ui::display_path(path)
        }
    }

    fn scope_name(&self) -> &'static str {
        if self.scope == Scope::User {
            "user"
        } else {
            "workspace"
        }
    }

    fn scope_title(&self) -> &'static str {
        if self.scope == Scope::User {
            "user"
        } else {
            "Workspace"
        }
    }

    /// Shows one message. A text that reads as a failure stays on screen.
    fn toast(&mut self, text: impl Into<String>, cx: &mut Context<Self>) {
        let text: String = text.into();
        if text.starts_with("Failed")
            || text.contains("error")
            || text.contains("Enter ")
            || text.contains("Choose ")
        {
            self.fail(text, cx);
        } else {
            self.note(text, cx);
        }
    }

    /// Keeps a failure on screen until it is closed.
    fn fail(&mut self, text: impl Into<SharedString>, cx: &mut Context<Self>) {
        let text = text.into();
        self.failures.retain(|shown| *shown != text);
        self.failures.push(text);
        if self.failures.len() > 5 {
            self.failures.remove(0);
        }
        cx.notify();
    }

    fn note(&mut self, text: impl Into<SharedString>, cx: &mut Context<Self>) {
        self.notes.push(text.into());
        cx.notify();
    }

    fn new_split(cx: &mut Context<Self>) -> (Entity<ResizableState>, Subscription) {
        let split = cx.new(|_| ResizableState::default());
        let sub = cx.subscribe(&split, |this, split, _: &ResizablePanelEvent, cx| {
            let Some(width) = split.read(cx).sizes().first().map(|size| f32::from(*size)) else {
                return;
            };
            if (this.sidebar_width - width).abs() < 0.5 {
                return;
            }
            this.sidebar_width = width;
            this.schedule_sidebar_save(cx);
            cx.notify();
        });
        (split, sub)
    }

    /// The person typed in a field.
    fn field_typed(&mut self, field: Field, text: String, cx: &mut Context<Self>) {
        match field {
            Field::Query => {
                if text != self.query {
                    self.query = text;
                    self.schedule_refilter(cx);
                }
            }
            Field::Registry => {
                if text != self.registry.query {
                    self.registry.query = text;
                    self.registry_query_changed(cx);
                }
            }
            Field::McpRegistry => {
                if text != self.mcp_registry.query {
                    self.mcp_registry.query = text;
                    self.mcp_registry_query_changed(cx);
                }
            }
            Field::Providers => self.providers_set_query(text, cx),
            field => *self.slot(field) = text,
        }
        cx.notify();
    }

    /// Enter in a single-line field.
    fn field_submitted(&mut self, field: Field, text: String, cx: &mut Context<Self>) {
        match field {
            Field::Query => {
                self.query = text;
                self.refresh_inventory();
            }
            Field::Registry => {
                self.registry.query = text;
                let typed = self.registry.query.trim().to_string();
                if engine::looks_like_repo(&typed) {
                    self.registry_open_repo(&typed, cx);
                } else {
                    self.registry_search_now(cx);
                }
            }
            Field::McpRegistry => {
                self.mcp_registry.query = text;
                self.mcp_registry_search_now(cx);
            }
            _ => return,
        }
        cx.notify();
    }

    fn slot(&mut self, field: Field) -> &mut String {
        match field {
            Field::Source => &mut self.source,
            Field::Name => &mut self.mcp_name,
            Field::Command => &mut self.mcp_command,
            Field::Url => &mut self.mcp_url,
            Field::Env => &mut self.mcp_env,
            Field::Headers => &mut self.mcp_headers,
            Field::Config => &mut self.mcp_config,
            Field::Query => &mut self.query,
            Field::Registry => &mut self.registry.query,
            Field::McpRegistry => &mut self.mcp_registry.query,
            Field::Providers => &mut self.providers.query,
        }
    }

    /// Fills a field: the value now, the input on the next frame, which has
    /// the window.
    fn set_field(&mut self, field: Field, text: &str, cx: &mut Context<Self>) {
        if field == Field::Providers {
            self.providers_set_query(text.to_string(), cx);
        } else {
            *self.slot(field) = text.to_string();
        }
        self.writes.push((field, text.to_string()));
        cx.notify();
    }

    fn write_input(
        &mut self,
        field: Field,
        text: String,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        let line = match field {
            Field::Source => &self.source_input,
            Field::Name => &self.name_input,
            Field::Command => &self.command_input,
            Field::Url => &self.url_input,
            Field::Query => &self.query_input,
            Field::Registry => &self.registry_input,
            Field::McpRegistry => &self.mcp_registry_input,
            Field::Providers => &self.providers_input,
            Field::Env | Field::Headers | Field::Config => {
                let area = match field {
                    Field::Env => &self.mcp_env_input,
                    Field::Headers => &self.mcp_headers_input,
                    _ => &self.mcp_config_input,
                };
                area.update(cx, |input, cx| input.set_value(text, window, cx));
                return;
            }
        };
        line.update(cx, |input, cx| input.set_value(text, window, cx));
    }

    /// Takes a workspace off the list. The folder itself is left alone.
    fn drop_project(&mut self, path: &str, cx: &mut Context<Self>) {
        self.projects.retain(|item| item != path);
        let mut active = self.active_project.clone();
        if active.as_deref() == Some(path) {
            active = self.projects.first().cloned();
        }
        engine::save_projects(self.machine.as_ref(), &self.projects, active.as_deref());
        if self.scope == Scope::Project {
            self.show_place(self.scope, active, cx);
        } else {
            self.active_project = active;
            cx.notify();
        }
    }

    /// The collected tree and preview for one entry, cached per inventory
    /// generation so revisiting a skill does not read the folder again.
    fn skill_files_for(&mut self, index: usize, cx: &mut Context<Self>) -> Rc<SkillFilesCache> {
        let key = (self.entries_gen, index);
        if let Some(files) = self.skill_files_cache.get(&key) {
            return files.clone();
        }
        self.skill_files_cache
            .retain(|(generation, _), _| *generation == self.entries_gen);
        let paths = self.entries[index].paths.clone();
        let files = Rc::new(match self.machine.clone() {
            None => SkillFilesCache::collect(&paths, key),
            Some(machine) => {
                self.read_remote_files(machine, paths, key, cx);
                SkillFilesCache {
                    key,
                    ..SkillFilesCache::empty()
                }
            }
        });
        if self.skill_files_cache.len() >= 64 {
            self.skill_files_cache.clear();
        }
        self.skill_files_cache.insert(key, files.clone());
        files
    }

    /// Puts the collected skill folder into the file tree.
    fn fill_tree(&mut self, cx: &mut Context<Self>) {
        let files = &self.skill_files;
        let root = files.root.clone().unwrap_or_default();
        let open = chosen_file(&root, &self.file_path, &files.items);
        let folders = open_folders(&root, &open, &files.items);
        let nodes = tree_nodes(&files.items, &folders);
        // The default file and preview were already read while collecting the
        // folder. Recording them first keeps the tree observer from reading
        // the same file again.
        if self.file_path.is_empty() && !files.default_open.is_empty() {
            self.file_path = files.default_open.clone();
            self.file_preview = files.default_preview.clone();
        }
        self.tree.update(cx, |tree, cx| {
            tree.set_items(nodes, cx);
            let at = tree.index_of(&SharedString::from(open));
            tree.set_selected_index(at, cx);
        });
    }

    /// Sends the input a dev command queued; the render has the window.
    #[cfg(feature = "devtools")]
    fn send_dev_input(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        if let Some(key) = self.dev_key.take() {
            window.defer(cx, move |window, cx| {
                if let Ok(keystroke) = gpui::Keystroke::parse(key.leak()) {
                    window.dispatch_keystroke(keystroke, cx);
                }
            });
        }
        if let Some(drag) = self.dev_drag.take() {
            window.defer(cx, move |window, cx| dispatch_dev_drag(window, drag, cx));
        }
        if let Some(pointer) = self.dev_pointer.take() {
            window.defer(cx, move |window, cx| {
                dispatch_dev_pointer(window, pointer, cx)
            });
        }
    }

    fn reload(&mut self, cx: &mut Context<Self>) {
        // The provider folders depend on the scope and the workspace.
        self.providers_invalidate(cx);
        self.load_job += 1;
        let job = self.load_job;
        if self.scope == Scope::Project && self.dir().is_none() {
            self.entries.clear();
            self.entries_gen = self.entries_gen.wrapping_add(1);
            self.status = "Choose a workspace".into();
            self.busy = false;
            self.refresh_inventory();
            cx.notify();
            return;
        }
        self.busy = true;
        self.status = "Loading".into();
        cx.notify();
        let scope = self.scope;
        let dir = self.dir().map(str::to_string);
        let machine = self.machine.clone();
        let disabled = self.disabled.clone();
        cx.spawn(async move |this, cx| {
            let (entries, mut errors) = cx
                .background_spawn(async move {
                    load_entries(machine.as_ref(), scope, dir.as_deref(), &disabled)
                })
                .await;
            errors.dedup();
            this.update(cx, |this, cx| {
                // A slow load of the scope that was left must not show its
                // entries here: Remove would act on this scope.
                if this.load_job != job {
                    return;
                }
                let skills = entries
                    .iter()
                    .filter(|entry| entry.kind == Kind::Skill)
                    .count();
                let mcps = entries.len().saturating_sub(skills);
                this.status = if errors.is_empty() {
                    format!("{skills} skills · {mcps} mcp")
                } else {
                    "Load failed".into()
                };
                if !errors.is_empty() {
                    this.fail(errors.join("\n"), cx);
                }
                let before = std::mem::replace(&mut this.entries, entries);
                this.entries_gen = this.entries_gen.wrapping_add(1);
                follow_selection(this, &before);
                self_keep_selection(this);
                this.busy = false;
                this.refresh_inventory();
                cx.notify();
                this.maybe_auto_probe(cx);
            })
            .ok();
        })
        .detach();
    }

    /// Measures the MCPs a load left without a token number, once per load.
    fn maybe_auto_probe(&mut self, cx: &mut Context<Self>) {
        if self.probed_gen == self.entries_gen {
            return;
        }
        self.probed_gen = self.entries_gen;
        // A probe starts the servers. On another machine only a click does.
        if self.machine.is_some() {
            return;
        }
        let keys = auto_probe_keys(&self.entries);
        if !keys.is_empty() {
            self.probe_mcp(keys, false, cx);
        }
    }

    /// Runs `synca mcp probe` for the selected keys in the background, then
    /// reloads so the sidebar picks up the measured tokens.
    /// A failure found without being asked is shown once: a load that probes
    /// again stays quiet until the failure changes.
    fn probe_mcp(&mut self, keys: Vec<String>, asked: bool, cx: &mut Context<Self>) {
        if self.busy || keys.is_empty() {
            return;
        }
        let args = match engine::mcp_probe_args(self.scope, self.dir(), &keys) {
            Ok(args) => args,
            Err(message) => {
                self.toast(message, cx);
                return;
            }
        };
        self.busy = true;
        cx.notify();
        let place = format!("{} {}", self.scope_name(), self.dir().unwrap_or_default());
        let machine = self.machine.clone();
        cx.spawn(async move |this, cx| {
            let result = cx
                .background_spawn(
                    async move { ns_ui::run_tool_on(machine.as_ref(), "synca", &args) },
                )
                .await;
            this.update(cx, |this, cx| {
                this.busy = false;
                let text = result.text();
                let rows = if result.ok {
                    engine::parse_probe(&text)
                        .map_err(|message| format!("Failed to probe MCPs: {message}"))
                } else {
                    Err(engine::probe_failure(&text))
                };
                match rows {
                    Ok(rows) => {
                        let message = engine::probe_toast(&rows);
                        match probe_news(&mut this.probe_failures, &place, &rows, asked) {
                            // A probe that failed stays on screen.
                            ProbeNews::Failure => this.fail(message, cx),
                            ProbeNews::Result => this.note(message, cx),
                            ProbeNews::Known => {}
                        }
                    }
                    Err(message) => {
                        let id = (place, String::new(), message.clone());
                        if this.probe_failures.insert(id) || asked {
                            this.toast(message, cx);
                        }
                    }
                }
                if result.ok {
                    this.reload(cx);
                }
            })
            .ok();
        })
        .detach();
    }

    /// Rebuilds the inventory cache when an input moved, and nothing when one
    /// did not. Returns whether the cached rows changed.
    fn refresh_inventory(&mut self) -> bool {
        let mut changed = false;
        if self.inventory.entries_gen != self.entries_gen {
            self.inventory.rebuild_entries(&self.entries);
            self.inventory.entries_gen = self.entries_gen;
            changed = true;
        }
        let needle = self.query.trim().to_lowercase();
        let sorts = (self.skill_sort, self.mcp_sort);
        if changed
            || self.inventory.query_key != needle
            || (self.inventory.skill_sort, self.inventory.mcp_sort) != sorts
        {
            self.inventory.skill_sort = sorts.0;
            self.inventory.mcp_sort = sorts.1;
            self.inventory.refilter(&needle);
            changed = true;
        }
        changed
    }

    /// Name, origin, sync, then tokens — per table. A third press on the same
    /// column restores load order.
    fn set_sort(&mut self, kind: Kind, column: SortColumn, cx: &mut Context<Self>) {
        let current = match kind {
            Kind::Skill => self.skill_sort,
            Kind::Mcp => self.mcp_sort,
        };
        let next = if current.column != column {
            ListSort {
                column,
                ascending: true,
            }
        } else if current.ascending {
            ListSort {
                column,
                ascending: false,
            }
        } else {
            ListSort::default()
        };
        match kind {
            Kind::Skill => self.skill_sort = next,
            Kind::Mcp => self.mcp_sort = next,
        }
        self.refresh_inventory();
        cx.notify();
    }

    /// Queues a refilter after the search goes quiet. A newer keystroke bumps
    /// the job and the older timer does nothing.
    fn schedule_refilter(&mut self, cx: &mut Context<Self>) {
        self.query_job = self.query_job.wrapping_add(1);
        let job = self.query_job;
        cx.spawn(async move |this, cx| {
            cx.background_executor()
                .timer(Duration::from_millis(QUERY_DEBOUNCE_MS))
                .await;
            this.update(cx, |this, cx| {
                if this.query_job != job {
                    return;
                }
                if this.refresh_inventory() {
                    cx.notify();
                }
            })
            .ok();
        })
        .detach();
    }

    /// Persists the sidebar width once a drag settles; a newer drag bumps the
    /// job and the older timer does nothing.
    fn schedule_sidebar_save(&mut self, cx: &mut Context<Self>) {
        self.sidebar_job = self.sidebar_job.wrapping_add(1);
        let job = self.sidebar_job;
        cx.spawn(async move |this, cx| {
            cx.background_executor()
                .timer(Duration::from_millis(SIDEBAR_SAVE_MS))
                .await;
            this.update(cx, |this, cx| {
                if this.sidebar_job != job {
                    return;
                }
                let width = this.sidebar_width;
                // `defaults` shells out, so it must not run on the UI thread.
                cx.background_spawn(async move {
                    engine::save_sidebar_width(width);
                })
                .detach();
            })
            .ok();
        })
        .detach();
    }

    /// Sets the search from outside the input (dev commands, state restore)
    /// and refilters at once, so the next draw sees the new rows.
    #[cfg(feature = "devtools")]
    pub(crate) fn apply_query(&mut self, query: &str, cx: &mut Context<Self>) {
        self.query_job = self.query_job.wrapping_add(1);
        self.set_field(Field::Query, query, cx);
        self.refresh_inventory();
    }

    fn load_activity(&mut self) {
        self.activity = engine::activity_page(&engine::activity_path(), self.activity_limit);
    }

    fn toggle_activity(&mut self, cx: &mut Context<Self>) {
        self.panel = if self.panel == Panel::Activity {
            Panel::Closed
        } else {
            Panel::Activity
        };
        if self.panel == Panel::Activity {
            self.load_activity();
            ns_ui::show_detail();
        }
        self.persist_panel(cx);
        self.publish_menus(cx);
        cx.notify();
    }

    fn toggle_settings(&mut self, cx: &mut Context<Self>) {
        self.panel = if self.panel == Panel::Settings {
            Panel::Closed
        } else {
            Panel::Settings
        };
        if self.panel == Panel::Settings {
            ns_ui::show_detail();
        }
        self.providers_activate(cx);
        self.persist_panel(cx);
        self.publish_menus(cx);
        cx.notify();
    }

    fn set_light(&mut self, light: bool, cx: &mut Context<Self>) {
        self.light = light;
        ns_ui::set_light(light);
        ns_ui::apply_kit_theme(light, cx);
        cx.spawn(async move |_this, cx| {
            cx.background_spawn(async move { engine::write_flag("synca.light", light) })
                .await;
        })
        .detach();
        cx.refresh_windows();
    }

    fn persist_panel(&self, cx: &mut Context<Self>) {
        let activity = self.panel == Panel::Activity;
        let settings = self.panel == Panel::Settings;
        cx.spawn(async move |_this, cx| {
            cx.background_spawn(async move {
                engine::write_flag("synca.showActivity", activity);
                engine::write_flag("synca.showSettings", settings);
            })
            .await;
        })
        .detach();
    }

    /// Menu actions dispatch from the focused node and then to global listeners.
    /// The listener is registered on `App` so a click in the menu bar still
    /// reaches this window when no text field is focused.
    fn install_menus(&self, cx: &mut Context<Self>) {
        // Weak: picking a machine replaces this view, and these listeners stay.
        let entity = cx.weak_entity();
        cx.bind_keys([
            KeyBinding::new("cmd-alt-l", ToggleActivity, None),
            KeyBinding::new("cmd-,", ToggleSettings, None),
            KeyBinding::new("cmd-1", InstallSkillTab, None),
            KeyBinding::new("cmd-2", InstallMcpTab, None),
            KeyBinding::new("cmd-3", InstallRegistryTab, None),
            KeyBinding::new("cmd-4", InstallMcpRegistryTab, None),
        ]);
        let app: &mut App = cx;
        let activity = entity.clone();
        app.on_action(move |_: &ToggleActivity, app| {
            activity
                .update(app, |this, cx| this.toggle_activity(cx))
                .ok();
        });
        let skill_tab = entity.clone();
        app.on_action(move |_: &InstallSkillTab, app| {
            skill_tab
                .update(app, |this, cx| this.pick_install_tab(InstallTab::Skill, cx))
                .ok();
        });
        let mcp_tab = entity.clone();
        app.on_action(move |_: &InstallMcpTab, app| {
            mcp_tab
                .update(app, |this, cx| this.pick_install_tab(InstallTab::Mcp, cx))
                .ok();
        });
        let registry_tab = entity.clone();
        app.on_action(move |_: &InstallRegistryTab, app| {
            registry_tab
                .update(app, |this, cx| {
                    this.pick_install_tab(InstallTab::Registry, cx)
                })
                .ok();
        });
        let mcp_registry_tab = entity.clone();
        app.on_action(move |_: &InstallMcpRegistryTab, app| {
            mcp_registry_tab
                .update(app, |this, cx| {
                    this.pick_install_tab(InstallTab::McpRegistry, cx)
                })
                .ok();
        });
        app.on_action(move |_: &ToggleSettings, app| {
            entity.update(app, |this, cx| this.toggle_settings(cx)).ok();
        });
        self.publish_menus(cx);
    }

    fn publish_menus(&self, cx: &mut Context<Self>) {
        let activity = self.panel == Panel::Activity;
        let settings = self.panel == Panel::Settings;
        cx.set_menus(
            ns_ui::keys::StandardMenus::new("Synca", cx)
                .kit_edit()
                .menu(Menu::new("View").items(vec![
                MenuItem::action(
                    if activity {
                        "Hide Activity"
                    } else {
                        "Show Activity"
                    },
                    ToggleActivity,
                )
                .checked(activity),
                MenuItem::action(
                    if settings {
                        "Hide Settings"
                    } else {
                        "Show Settings"
                    },
                    ToggleSettings,
                )
                .checked(settings),
            ]))
                .build(),
        );
    }

    fn run(&mut self, args: Vec<String>, kind: &'static str, cx: &mut Context<Self>, after: After) {
        if let Err(error) = engine::scope_args(self.scope, self.dir())
            && args.iter().any(|arg| arg == "--scope")
        {
            self.fail(error, cx);
            return;
        }
        self.busy = true;
        // A dry run changes nothing.
        let changes = usize::from(!matches!(after, After::Plan(..)));
        self.changing += changes;
        cx.notify();
        let asked = self.place();
        let scope = self.scope_log();
        let display = engine::shown_command(&args);
        let path = engine::activity_path();
        let machine = self.machine.clone();
        cx.spawn(async move |this, cx| {
            let result = cx
                .background_spawn(
                    async move { ns_ui::run_tool_on(machine.as_ref(), "synca", &args) },
                )
                .await;
            let status = if result.ok { kind } else { "error" };
            engine::activity_append(&path, &scope, &display, status, result.code, &result.text());
            let text = result.text();
            let ok = result.ok;
            this.update(cx, |this, cx| {
                this.busy = false;
                this.changing -= changes;
                this.load_activity();
                match after {
                    After::Reload => {
                        let message = engine::outcome_message(ok, &text);
                        if ok {
                            this.toast(message, cx);
                        } else {
                            this.fail(message, cx);
                        }
                        this.route = Route::List;
                        this.reload(cx);
                    }
                    After::Plan(title, apply) => {
                        // `mcp update` exits non-zero when one server fails
                        // and still plans the rest; that plan is shown.
                        let partial = !ok
                            && matches!(apply, Apply::UpdateMcp(_))
                            && engine::has_actions(&text);
                        if !ok {
                            let message = if partial {
                                "Some MCP servers could not be updated — see the plan notes".into()
                            } else {
                                engine::failure_message(&text)
                            };
                            this.fail(message, cx);
                        }
                        if (ok || partial) && asked != this.place() {
                            this.fail(PLAN_MOVED, cx);
                        } else if ok || partial {
                            let (chips, conflicts) = engine::parse_plan(&text);
                            this.plan = Some(PlanView {
                                place: asked,
                                title,
                                notes: engine::plan_notes(&text),
                                output: text,
                                conflicts,
                                chips,
                                apply,
                            });
                            this.plan_clean = None;
                            this.route = Route::Plan;
                        }
                        cx.notify();
                    }
                    After::Update => {
                        if !ok && let Some(message) = engine::contract_failure(&text) {
                            this.fail(message.clone(), cx);
                            this.update_text = message;
                            this.update_clean = None;
                            this.update_ready = false;
                            this.update_url.clear();
                            cx.notify();
                            return;
                        }
                        let report = ns_ui::parse_update("synca", &text);
                        if !report.available && report.latest.is_empty() {
                            this.fail(report.text.clone(), cx);
                        } else {
                            this.note(report.text.clone(), cx);
                        }
                        this.update_text = report.text;
                        this.update_clean = None;
                        this.update_ready = report.available;
                        this.update_url = report.url;
                        cx.notify();
                    }
                }
            })
            .ok();
        })
        .detach();
    }

    fn plan_sync(&mut self, target: Target, key: Option<String>, cx: &mut Context<Self>) {
        match engine::sync_plan(self.scope, self.dir(), target, key.as_deref()) {
            Ok(args) => {
                let title = match (&key, target) {
                    (Some(key), Target::Skills) => format!("sync skills · {key}"),
                    (Some(key), Target::Mcp) => format!("sync mcp · {key}"),
                    _ => format!(
                        "sync {}",
                        match target {
                            Target::Skills => "skills",
                            Target::Mcp => "mcp",
                            Target::All => "all",
                        }
                    ),
                };
                let args = engine::with_agents(args, &self.disabled);
                self.run(
                    args,
                    "dry-run",
                    cx,
                    After::Plan(title, Apply::Sync { target, key }),
                );
            }
            Err(error) => self.fail(error, cx),
        }
    }

    /// `skills update --dry-run`: the check for updates. An empty `names`
    /// covers every remote skill. Apply runs the same command without the dry run.
    fn plan_updates(&mut self, names: Vec<String>, cx: &mut Context<Self>) {
        match engine::update_args(self.scope, self.dir(), &names, true) {
            Ok(args) => {
                let title = match names.as_slice() {
                    [] => "check updates".to_string(),
                    [one] => format!("update skill · {one}"),
                    many => format!("update {} skills", many.len()),
                };
                self.run(
                    engine::with_agents(args, &self.disabled),
                    "dry-run",
                    cx,
                    After::Plan(title, Apply::Update(names)),
                );
            }
            Err(error) => self.fail(error, cx),
        }
    }

    /// `mcp update --dry-run`: re-read the recorded registry source of the
    /// named servers. Apply runs the same command without the dry run.
    fn plan_mcp_updates(&mut self, names: Vec<String>, cx: &mut Context<Self>) {
        match engine::mcp_update_args(self.scope, self.dir(), &names, true) {
            Ok(args) => {
                let title = match names.as_slice() {
                    [] => "check mcp updates".to_string(),
                    [one] => format!("update mcp · {one}"),
                    many => format!("update {} MCP servers", many.len()),
                };
                self.run(
                    engine::with_agents(args, &self.disabled),
                    "dry-run",
                    cx,
                    After::Plan(title, Apply::UpdateMcp(names)),
                );
            }
            Err(error) => self.fail(error, cx),
        }
    }

    /// `skills restore --dry-run`: what the lock file would reinstall.
    fn plan_restore(&mut self, cx: &mut Context<Self>) {
        match engine::restore_args(self.scope, self.dir(), true) {
            Ok(args) => self.run(
                engine::with_agents(args, &self.disabled),
                "dry-run",
                cx,
                After::Plan("restore from lock".into(), Apply::Restore),
            ),
            Err(error) => self.fail(error, cx),
        }
    }

    /// Opens the Install dialog on `tab`.
    fn open_install(&mut self, tab: InstallTab, cx: &mut Context<Self>) {
        if tab == InstallTab::Mcp {
            self.reset_mcp_form(cx);
        }
        self.onboarding = Some(tab);
        if tab == InstallTab::Registry {
            self.registry_activate(cx);
        }
        if tab == InstallTab::McpRegistry {
            self.mcp_registry_activate(cx);
        }
        cx.notify();
    }

    /// Clears every MCP install-form field, inputs included.
    fn reset_mcp_form(&mut self, cx: &mut Context<Self>) {
        for field in [
            Field::Name,
            Field::Command,
            Field::Url,
            Field::Env,
            Field::Headers,
            Field::Config,
        ] {
            self.set_field(field, "", cx);
        }
        self.mcp_transport_kind = McpTransportKind::Stdio;
        self.mcp_transport = "stdio".into();
        self.mcp_enabled = true;
    }

    fn pick_install_tab(&mut self, tab: InstallTab, cx: &mut Context<Self>) {
        if self.onboarding.is_some() && self.onboarding != Some(tab) {
            self.onboarding = Some(tab);
            if tab == InstallTab::Registry {
                self.registry_activate(cx);
            }
            if tab == InstallTab::McpRegistry {
                self.mcp_registry_activate(cx);
            }
            cx.notify();
        } else {
            cx.propagate();
        }
    }

    fn preview_install(&mut self, cx: &mut Context<Self>) {
        let raw = self.source.trim().to_string();
        let source = if self.skill_source_kind == SkillSourceKind::Json {
            match Self::json_skill_source(&raw) {
                Ok(source) => source,
                Err(error) => {
                    self.fail(error, cx);
                    return;
                }
            }
        } else {
            raw
        };
        if source.is_empty() {
            self.fail("Enter a skill source or JSON descriptor.", cx);
            return;
        }
        self.onboarding = None;
        match engine::install_args(self.scope, self.dir(), &source, true) {
            Ok(args) => self.run(
                engine::with_agents(args, &self.disabled),
                "dry-run",
                cx,
                After::Plan(format!("install skill · {source}"), Apply::Install(source)),
            ),
            Err(error) => self.fail(error, cx),
        }
    }

    fn preview_mcp(&mut self, cx: &mut Context<Self>) {
        if self.mcp_transport_kind == McpTransportKind::Json
            && let Err(error) = Self::apply_json_mcp_fields(self)
        {
            self.fail(error, cx);
            return;
        }

        let name = self.mcp_name.trim().to_string();
        if name.is_empty() {
            self.fail("Enter an MCP name or JSON config with a name.", cx);
            return;
        }
        let env = match parse_key_lines("Environment", &self.mcp_env) {
            Ok(pairs) => pairs,
            Err(error) => {
                self.fail(error, cx);
                return;
            }
        };
        let headers = match parse_key_lines("Headers", &self.mcp_headers) {
            Ok(pairs) => pairs,
            Err(error) => {
                self.fail(error, cx);
                return;
            }
        };
        let command = self.mcp_command.trim();
        let url = self.mcp_url.trim();
        match self.mcp_transport_kind {
            McpTransportKind::Stdio if command.is_empty() => {
                self.fail("A stdio server needs a command.", cx);
                return;
            }
            McpTransportKind::Http | McpTransportKind::Sse => {
                if url.is_empty() {
                    self.fail("An http or sse server needs a URL.", cx);
                    return;
                }
                if !url.starts_with("http://") && !url.starts_with("https://") {
                    self.fail("The URL must start with http:// or https://.", cx);
                    return;
                }
            }
            _ => {}
        }
        self.onboarding = None;
        match engine::add_mcp(
            self.scope,
            self.dir(),
            &name,
            &self.mcp_transport,
            command,
            url,
            &env,
            &headers,
            self.mcp_enabled,
            true,
        ) {
            Ok(args) => {
                let apply = Apply::AddMcp {
                    name: name.clone(),
                    transport: self.mcp_transport.clone(),
                    command: command.into(),
                    url: url.into(),
                    env,
                    headers,
                    enabled: self.mcp_enabled,
                };
                self.run(
                    engine::with_agents(args, &self.disabled),
                    "dry-run",
                    cx,
                    After::Plan(format!("add mcp · {name}"), apply),
                );
            }
            Err(error) => self.fail(error, cx),
        }
    }

    fn apply_plan(&mut self, cx: &mut Context<Self>) {
        // A second click would run the same commands again beside the first.
        if self.applying {
            return;
        }
        let Some(plan) = self.plan.clone() else {
            return;
        };
        // Apply must do what the plan on screen says.
        if plan.place != self.place() {
            self.plan = None;
            self.route = Route::List;
            self.fail(PLAN_MOVED, cx);
            return;
        }
        let Place {
            scope,
            dir,
            disabled,
        } = plan.place.clone();
        self.applying = true;
        self.changing += 1;
        self.busy = true;
        cx.notify();
        let log_path = engine::activity_path();
        let scope_name = self.scope_log();
        let machine = self.machine.clone();
        cx.spawn(async move |this, cx| {
            let message = cx
                .background_spawn(async move {
                    apply_now(
                        scope,
                        dir.as_deref(),
                        &disabled,
                        &plan,
                        &log_path,
                        &scope_name,
                        machine.as_ref(),
                    )
                })
                .await;
            this.update(cx, |this, cx| {
                this.applying = false;
                this.changing -= 1;
                this.busy = false;
                this.route = Route::List;
                this.load_activity();
                match message {
                    Ok(message) => this.note(message, cx),
                    Err(message) => this.fail(message, cx),
                }
                this.reload(cx);
            })
            .ok();
        })
        .detach();
    }
    fn json_skill_source(raw: &str) -> Result<String, String> {
        let value: serde_json::Value =
            serde_json::from_str(raw).map_err(|error| format!("Invalid skill JSON: {error}"))?;
        value
            .get("source")
            .or_else(|| value.get("url"))
            .and_then(|value| value.as_str())
            .map(str::to_string)
            .filter(|value| !value.trim().is_empty())
            .ok_or_else(|| "Skill JSON needs a non-empty string field: source or url.".into())
    }

    fn apply_json_mcp_fields(window: &mut SyncaWindow) -> Result<(), String> {
        let parsed = parse_json_mcp(&window.mcp_config)?;
        window.mcp_name = parsed.name;
        window.mcp_transport = parsed.transport.clone();
        window.mcp_transport_kind = match parsed.transport.as_str() {
            "http" => McpTransportKind::Http,
            "sse" => McpTransportKind::Sse,
            _ => McpTransportKind::Stdio,
        };
        if let Some(url) = parsed.url {
            window.mcp_url = url;
        }
        if let Some(command) = parsed.command {
            window.mcp_command = command;
        }
        window.mcp_env = parsed.env;
        window.mcp_headers = parsed.headers;
        if let Some(enabled) = parsed.enabled {
            window.mcp_enabled = enabled;
        }
        Ok(())
    }

    fn confirm(&mut self, cx: &mut Context<Self>) {
        let Some(pending) = self.pending.take() else {
            return;
        };
        self.ask = None;
        match pending {
            Pending::Remove { keys, kind } => {
                let mut commands = Vec::new();
                for key in &keys {
                    let command = match kind {
                        Kind::Skill => {
                            engine::remove_skill(self.scope, self.dir(), key, true, None)
                        }
                        Kind::Mcp => engine::remove_mcp(self.scope, self.dir(), key, None, false),
                    };
                    match command {
                        Ok(args) => commands.push(args),
                        Err(error) => {
                            self.fail(error, cx);
                            return;
                        }
                    }
                }
                self.run_batch(commands, "removed", cx);
            }
            Pending::SyncMany { target, keys } => {
                let mut commands = Vec::new();
                for key in &keys {
                    match engine::sync_apply(self.scope, self.dir(), target, Some(key)) {
                        Ok(args) => commands.push(engine::with_agents(args, &self.disabled)),
                        Err(error) => {
                            self.fail(error, cx);
                            return;
                        }
                    }
                }
                self.run_batch(commands, "synced", cx);
            }
            Pending::SyncAll => {
                match engine::sync_apply(self.scope, self.dir(), Target::All, None) {
                    Ok(args) => self.run(
                        engine::with_agents(args, &self.disabled),
                        "synced",
                        cx,
                        After::Reload,
                    ),
                    Err(error) => self.fail(error, cx),
                }
            }
            Pending::ClearProvider(id) => self.clear_provider(id, cx),
            Pending::InstallUpdate => self.run(
                vec!["update".into(), "--json".into()],
                "ok",
                cx,
                After::Update,
            ),
            Pending::ClearActivity => {
                engine::activity_clear(&engine::activity_path());
                self.activity.clear();
                self.toast("Activity cleared.", cx);
            }
        }
    }

    /// Runs one CLI command per key in a single background pass, logging each
    /// to Activity, then reloads once. A failure does not stop the rest; the
    /// toast reports the score and the first failure.
    fn run_batch(
        &mut self,
        commands: Vec<Vec<String>>,
        done: &'static str,
        cx: &mut Context<Self>,
    ) {
        if commands.is_empty() {
            return;
        }
        self.busy = true;
        cx.notify();
        let scope = self.scope_log();
        let path = engine::activity_path();
        let machine = self.machine.clone();
        self.changing += 1;
        cx.spawn(async move |this, cx| {
            let (ok, total, failure) = cx
                .background_spawn(async move {
                    let total = commands.len();
                    let mut ok = 0;
                    let mut failure = None;
                    let machine = machine.as_ref();
                    for args in commands {
                        let display = engine::shown_command(&args);
                        let result = ns_ui::run_tool_on(machine, "synca", &args);
                        let status = if result.ok { "ok" } else { "error" };
                        engine::activity_append(
                            &path,
                            &scope,
                            &display,
                            status,
                            result.code,
                            &result.text(),
                        );
                        let text = result.text();
                        if result.ok {
                            ok += 1;
                        } else if failure.is_none() {
                            failure = Some(engine::failure_message(&text));
                        }
                    }
                    (ok, total, failure)
                })
                .await;
            this.update(cx, |this, cx| {
                this.busy = false;
                this.changing -= 1;
                this.route = Route::List;
                this.load_activity();
                let score = format!("{ok}/{total} {done}");
                match failure {
                    Some(message) => this.fail(format!("{score}\n{message}"), cx),
                    None => this.toast(score, cx),
                }
                this.reload(cx);
            })
            .ok();
        })
        .detach();
    }

    fn clear_provider(&mut self, id: String, cx: &mut Context<Self>) {
        match engine::clear_provider(self.scope, self.dir(), &id) {
            Ok(args) => self.run(args, "ok", cx, After::Reload),
            Err(error) => self.fail(error, cx),
        }
    }

    fn ask_for(
        &mut self,
        title: &str,
        message: &str,
        confirm: &str,
        pending: Pending,
        cx: &mut Context<Self>,
    ) {
        // Every question names the machine it is about. The activity log is here.
        let title = match title.strip_suffix('?') {
            Some(question) if !matches!(pending, Pending::ClearActivity) => {
                format!("{question}{}?", on_machine(self.machine.as_ref()))
            }
            _ => title.to_string(),
        };
        self.ask = Some(Ask {
            title,
            message: message.into(),
            confirm: confirm.into(),
        });
        self.pending = Some(pending);
        cx.notify();
    }

    /// Escape, the scrim, and Cancel land here. Confirm takes `pending` first,
    /// so a close that follows it finds nothing left to drop.
    fn cancel_ask(&mut self, cx: &mut Context<Self>) {
        if self.ask.is_none() && self.pending.is_none() {
            return;
        }
        self.ask = None;
        self.pending = None;
        cx.notify();
    }

    /// Adds a typed folder once the other machine says it is there.
    fn add_remote_project(&mut self, typed: String, cx: &mut Context<Self>) {
        let Some(machine) = self.machine.clone() else {
            return;
        };
        cx.spawn(async move |this, cx| {
            let found = cx
                .background_spawn(async move { remote::folder(&machine, &typed) })
                .await;
            this.update(cx, |this, cx| match found {
                Ok(path) => this.add_project(path, cx),
                Err(error) => this.fail(error, cx),
            })
            .ok();
        })
        .detach();
    }

    fn add_project(&mut self, path: String, cx: &mut Context<Self>) {
        if !self.projects.iter().any(|item| item == &path) {
            self.projects.push(path.clone());
        }
        engine::save_projects(self.machine.as_ref(), &self.projects, Some(&path));
        if self.scope == Scope::Project {
            self.show_place(self.scope, Some(path), cx);
        } else {
            self.active_project = Some(path);
            cx.notify();
        }
    }

    fn on_list_key(&mut self, key: SidebarKey, cx: &mut Context<Self>) {
        if key == SidebarKey::Open {
            ns_ui::show_detail();
            cx.notify();
            return;
        }
        let visible = self.inventory.visible();
        let current = self
            .selected
            .and_then(|selected| visible.iter().position(|index| *index == selected));
        let Some(pos) = sidebar_step(current, visible.len(), key) else {
            return;
        };
        let index = visible[pos];
        sidebar_reveal(
            &self.list_scroll,
            self.inventory.row_top(index),
            SIDEBAR_ROW_H,
        );
        if self.selected != Some(index) {
            self.route = Route::List;
            self.selected = Some(index);
            self.reset_file();
        }
        self.bulk.clear();
        self.bulk.insert(index);
        self.anchor = Some(index);
        cx.notify();
    }

    /// A plain click selects one row; Cmd/Ctrl toggles one more; Shift extends
    /// the range from the anchor. The primary row is always in `bulk`.
    fn click_row(&mut self, index: usize, modifiers: gpui::Modifiers, cx: &mut Context<Self>) {
        if modifiers.shift {
            self.extend_to(index, cx);
            return;
        }
        let before = self.selected;
        self.route = Route::List;
        if modifiers.secondary(cx) {
            if !self.bulk.remove(&index) {
                self.bulk.insert(index);
            }
            if self.bulk.is_empty() {
                self.bulk.insert(index);
            }
            if !self
                .selected
                .is_some_and(|selected| self.bulk.contains(&selected))
            {
                self.selected = self.bulk.iter().next().copied();
            }
        } else {
            self.bulk.clear();
            self.bulk.insert(index);
            self.selected = Some(index);
            self.anchor = Some(index);
        }
        if self.selected != before {
            self.reset_file();
        }
        cx.notify();
    }

    /// Selects the range between the anchor and `index`, replacing the rest.
    fn extend_to(&mut self, index: usize, cx: &mut Context<Self>) {
        let visible = self.inventory.visible();
        let anchor = self.anchor.or(self.selected).unwrap_or(index);
        let (Some(from), Some(to)) = (
            visible.iter().position(|item| *item == anchor),
            visible.iter().position(|item| *item == index),
        ) else {
            return;
        };
        self.route = Route::List;
        self.bulk = visible[from.min(to)..=from.max(to)]
            .iter()
            .copied()
            .collect();
        self.selected = Some(index);
        sidebar_reveal(
            &self.list_scroll,
            self.inventory.row_top(index),
            SIDEBAR_ROW_H,
        );
        self.reset_file();
        cx.notify();
    }

    /// Keys with a modifier, which `sidebar_keys` lets through: Cmd/Ctrl+A
    /// selects every visible row, Shift+Up/Down extends the range, Escape
    /// collapses back to the primary row.
    fn on_list_modified_key(&mut self, event: &gpui::KeyDownEvent, cx: &mut Context<Self>) {
        let keystroke = &event.keystroke;
        let modifiers = keystroke.modifiers;
        let visible = self.inventory.visible();
        if visible.is_empty() {
            return;
        }
        if modifiers.secondary(cx) && keystroke.key == "a" {
            self.bulk = visible.iter().copied().collect();
            if self.selected.is_none() {
                self.selected = visible.first().copied();
                self.anchor = self.selected;
            }
            cx.stop_propagation();
            cx.notify();
            return;
        }
        if modifiers.shift && !modifiers.secondary(cx) {
            let Some(delta) = (match keystroke.key.as_str() {
                "up" => Some(-1),
                "down" => Some(1),
                _ => None,
            }) else {
                return;
            };
            let current = self
                .selected
                .and_then(|selected| visible.iter().position(|item| *item == selected))
                .unwrap_or(0);
            let next = (current as isize + delta).clamp(0, visible.len() as isize - 1) as usize;
            self.extend_to(visible[next], cx);
            cx.stop_propagation();
            return;
        }
        if keystroke.key == "escape" && self.bulk.len() > 1 {
            self.bulk.retain(|index| Some(*index) == self.selected);
            if let Some(selected) = self.selected {
                self.anchor = Some(selected);
            }
            cx.notify();
        }
    }

    /// Drops the open file so the next detail render collects it again, and
    /// restarts the preview scroll from the top.
    fn reset_file(&mut self) {
        self.file_preview.clear();
        self.file_path.clear();
        self.file_scroll = ScrollHandle::new();
    }

    /// Makes `index` the primary row without dropping the rest of the bulk.
    fn show_row(&mut self, index: usize, cx: &mut Context<Self>) {
        if self.selected != Some(index) {
            self.reset_file();
        }
        self.route = Route::List;
        self.selected = Some(index);
        self.bulk.insert(index);
        self.anchor.get_or_insert(index);
        sidebar_reveal(
            &self.list_scroll,
            self.inventory.row_top(index),
            SIDEBAR_ROW_H,
        );
        ns_ui::show_detail();
        cx.notify();
    }

    /// A row outside the selection joins it before its menu opens, so the menu
    /// speaks for the row under the pointer unless it was already part of a
    /// bulk selection.
    fn right_click_row(&mut self, index: usize, cx: &mut Context<Self>) {
        if !self.bulk.contains(&index) {
            self.click_row(index, gpui::Modifiers::default(), cx);
        }
        cx.notify();
    }

    /// Keys of the selected entries of one kind, in sidebar order.
    fn target_keys(&self, kind: Kind) -> Vec<String> {
        keys_for_kind(&self.entries, &self.bulk, kind)
    }

    /// Confirm a full delete. Skills lose the canonical tree and every agent
    /// link. MCP servers lose the hub entry and every agent config. There is
    /// no agent subset, so a leftover link cannot dangle.
    fn ask_remove(&mut self, keys: Vec<String>, kind: Kind, cx: &mut Context<Self>) {
        let count = keys.len();
        let title = match (kind, keys.first()) {
            (Kind::Skill, Some(key)) if count == 1 => format!("Remove skill “{key}”?"),
            (Kind::Skill, _) => format!("Remove {count} skills?"),
            (Kind::Mcp, Some(key)) if count == 1 => format!("Remove MCP server “{key}”?"),
            (Kind::Mcp, _) => format!("Remove {count} MCP servers?"),
        };
        let message = match kind {
            Kind::Skill => {
                "Deletes the canonical copy and every agent link in this scope. This cannot be undone."
            }
            Kind::Mcp => {
                "Deletes the hub entry and the server from every agent config in this scope. This cannot be undone."
            }
        };
        let message = if count == 1 {
            message.to_string()
        } else {
            format!("{}\n{message}", keys.join(", "))
        };
        let confirm = if count == 1 {
            "Remove".to_string()
        } else {
            format!("Remove {count}")
        };
        self.ask_for(
            &title,
            &message,
            &confirm,
            Pending::Remove { keys, kind },
            cx,
        );
    }

    fn ask_sync_many(&mut self, target: Target, keys: Vec<String>, cx: &mut Context<Self>) {
        let count = keys.len();
        let what = match target {
            Target::Skills => "skills",
            Target::Mcp => "MCP servers",
            Target::All => "entries",
        };
        self.ask_for(
            &format!("Sync {count} {what}?"),
            "Applies the hub copy over the selected agent links, skipping conflicts.",
            &format!("Sync {count}"),
            Pending::SyncMany { target, keys },
            cx,
        );
    }

    fn ask_sync_all(&mut self, cx: &mut Context<Self>) {
        self.ask_for(
            "Sync all?",
            "Applies the hub copy of every skill and MCP server to the enabled agents, skipping conflicts.",
            "Sync all",
            Pending::SyncAll,
            cx,
        );
    }
}

/// Moves the selection to where its entries are after a load. It is kept as row
/// numbers, and an entry added or removed elsewhere shifts them: Remove would
/// then delete rows nobody picked.
fn follow_selection(window: &mut SyncaWindow, before: &[Entry]) {
    let at = |index: usize| moved_row(before, &window.entries, index);
    let bulk = window
        .bulk
        .iter()
        .filter_map(|index| at(*index))
        .collect::<BTreeSet<_>>();
    let anchor = window.anchor.and_then(at);
    let selected = window.selected.and_then(at);
    window.bulk = bulk;
    window.anchor = anchor;
    if selected.is_none() && window.selected.is_some() {
        window.reset_file();
    }
    // The selected entry is gone: another picked row, else its neighbour.
    window.selected = selected.or_else(|| {
        window.bulk.first().copied().or_else(|| {
            window
                .selected
                .filter(|_| !window.entries.is_empty())
                .map(|index| index.min(window.entries.len() - 1))
        })
    });
}

fn moved_row(before: &[Entry], after: &[Entry], index: usize) -> Option<usize> {
    let old = before.get(index)?;
    after
        .iter()
        .position(|entry| entry.kind == old.kind && entry.key == old.key)
}

fn self_keep_selection(window: &mut SyncaWindow) {
    window.bulk.retain(|index| *index < window.entries.len());
    if window
        .anchor
        .is_some_and(|anchor| anchor >= window.entries.len())
    {
        window.anchor = None;
    }
    if window.selected.is_none() && !window.entries.is_empty() {
        window.selected = Some(0);
        window.anchor = Some(0);
    }
    if let Some(selected) = window.selected {
        window.bulk.insert(selected);
        window.anchor.get_or_insert(selected);
    }
}

enum After {
    Reload,
    Plan(String, Apply),
    Update,
}

impl PlanView {
    fn clone_apply(apply: &Apply) -> Apply {
        match apply {
            Apply::Sync { target, key } => Apply::Sync {
                target: *target,
                key: key.clone(),
            },
            Apply::Install(source) => Apply::Install(source.clone()),
            Apply::Registry(source) => Apply::Registry(source.clone()),
            Apply::Update(names) => Apply::Update(names.clone()),
            Apply::UpdateMcp(names) => Apply::UpdateMcp(names.clone()),
            Apply::Restore => Apply::Restore,
            Apply::AddMcp {
                name,
                transport,
                command,
                url,
                env,
                headers,
                enabled,
            } => Apply::AddMcp {
                name: name.clone(),
                transport: transport.clone(),
                command: command.clone(),
                url: url.clone(),
                env: env.clone(),
                headers: headers.clone(),
                enabled: *enabled,
            },
        }
    }
}

impl Clone for PlanView {
    fn clone(&self) -> Self {
        Self {
            place: self.place.clone(),
            title: self.title.clone(),
            output: self.output.clone(),
            notes: self.notes.clone(),
            conflicts: self.conflicts.clone(),
            chips: self.chips.clone(),
            apply: Self::clone_apply(&self.apply),
        }
    }
}

fn apply_now(
    scope: Scope,
    dir: Option<&str>,
    disabled: &[String],
    plan: &PlanView,
    log_path: &std::path::Path,
    scope_name: &str,
    machine: Option<&Machine>,
) -> Result<String, String> {
    let mut failures = 0;
    for conflict in &plan.conflicts {
        if conflict.policy == Policy::Skip {
            continue;
        }
        let Ok(args) = engine::resolve(scope, dir, conflict) else {
            failures += 1;
            continue;
        };
        let args = engine::with_agents(args, disabled);
        let result = ns_ui::run_tool_on(machine, "synca", &args);
        engine::activity_append(
            log_path,
            scope_name,
            &engine::shown_command(&args),
            if result.ok { "ok" } else { "error" },
            result.code,
            &result.text(),
        );
        if !result.ok {
            failures += 1;
        }
    }
    let built = match &plan.apply {
        Apply::Sync { target, key } => engine::sync_apply(scope, dir, *target, key.as_deref()),
        Apply::Install(source) => engine::install_args(scope, dir, source, false),
        Apply::Registry(source) => engine::registry_install_args(scope, dir, source, false),
        Apply::Update(names) => engine::update_args(scope, dir, names, false),
        Apply::UpdateMcp(names) => engine::mcp_update_args(scope, dir, names, false),
        Apply::Restore => engine::restore_args(scope, dir, false),
        Apply::AddMcp {
            name,
            transport,
            command,
            url,
            env,
            headers,
            enabled,
        } => engine::add_mcp(
            scope, dir, name, transport, command, url, env, headers, *enabled, false,
        ),
    };
    let args = engine::with_agents(built?, disabled);
    let result = ns_ui::run_tool_on(machine, "synca", &args);
    engine::activity_append(
        log_path,
        scope_name,
        &engine::shown_command(&args),
        if result.ok { "ok" } else { "error" },
        result.code,
        &result.text(),
    );
    if !result.ok {
        failures += 1;
    }
    if failures == 0 {
        Ok(engine::applied_message(&plan.title, &result.text()))
    } else {
        Err(format!("{failures} step(s) failed — see Activity"))
    }
}

/// What the status bar says. `summary` describes the last load and is what
/// shows again when a command ends, so a command must not write into it.
fn status_bar_text(busy: bool, summary: &str) -> &str {
    if busy { "Working" } else { summary }
}

/// Names the feature that set `busy`. Reload says Loading, a plan says Applying,
/// and a command keeps the generic Working the status bar already uses.
fn synca_wait(window: &SyncaWindow) -> &'static str {
    if window.status == "Loading" {
        "Loading…"
    } else if window.route == Route::Plan {
        "Applying…"
    } else {
        "Working…"
    }
}

fn workspace_parts(path: &str) -> (String, String) {
    let trimmed = path.trim_end_matches('/');
    match trimmed.rsplit_once('/') {
        Some((parent, name)) if !name.is_empty() => (name.to_string(), parent.to_string()),
        _ => (trimmed.to_string(), String::new()),
    }
}

fn shown_scope(scope: &str) -> &str {
    match scope {
        "project" | "Project" => "workspace",
        other => other,
    }
}

/// How a skill or MCP detail pane uses the editor width, padding already removed.
#[derive(Clone, Copy, Debug, PartialEq)]
struct DetailLayout {
    /// Stat cards per row: 1, 2, or 4.
    card_cols: u32,
    /// File tree above the preview.
    files_stacked: bool,
    /// Agents card beside the stat cards.
    agents_beside: bool,
    tree_w: f32,
    /// Tree height when it sits above the preview.
    tree_h: f32,
    file_pane_h: f32,
}

fn detail_layout(content: f32) -> DetailLayout {
    if content < 460. {
        DetailLayout {
            card_cols: 1,
            files_stacked: true,
            agents_beside: false,
            tree_w: 0.,
            tree_h: 148.,
            file_pane_h: 440.,
        }
    } else if content < 640. {
        DetailLayout {
            card_cols: 2,
            files_stacked: true,
            agents_beside: false,
            tree_w: 0.,
            tree_h: 160.,
            file_pane_h: 480.,
        }
    } else if content < 800. {
        DetailLayout {
            card_cols: 2,
            files_stacked: false,
            agents_beside: false,
            tree_w: 200.,
            tree_h: 0.,
            file_pane_h: 460.,
        }
    } else if content < 1000. {
        DetailLayout {
            card_cols: 4,
            files_stacked: false,
            agents_beside: false,
            tree_w: 220.,
            tree_h: 0.,
            file_pane_h: 480.,
        }
    } else {
        DetailLayout {
            card_cols: 4,
            files_stacked: false,
            agents_beside: true,
            tree_w: 260.,
            tree_h: 0.,
            file_pane_h: 520.,
        }
    }
}

struct TreeItem {
    name: String,
    path: String,
    dir: bool,
    depth: u32,
}

fn collect_tree(dir: &std::path::Path, depth: u32, out: &mut Vec<TreeItem>) {
    if depth > 5 || out.len() >= 80 {
        return;
    }
    let Ok(read) = std::fs::read_dir(dir) else {
        return;
    };
    let mut entries: Vec<_> = read.flatten().collect();
    entries.sort_by(|left, right| {
        let left_dir = left.path().is_dir();
        let right_dir = right.path().is_dir();
        right_dir
            .cmp(&left_dir)
            .then_with(|| left.file_name().cmp(&right.file_name()))
    });
    for entry in entries {
        if out.len() >= 80 {
            return;
        }
        let path = entry.path();
        let Some(name) = path.file_name().and_then(|name| name.to_str()) else {
            continue;
        };
        if name.is_empty() || name.starts_with('.') {
            continue;
        }
        let dir = path.is_dir();
        out.push(TreeItem {
            name: name.to_string(),
            path: path.to_string_lossy().into_owned(),
            dir,
            depth,
        });
        if dir {
            collect_tree(&path, depth + 1, out);
        }
    }
}

/// The flat, depth-ordered `TreeItem`s as Kit's nested items keyed by path,
/// with the folders in `open` expanded.
fn tree_nodes(items: &[TreeItem], open: &[String]) -> Vec<Node> {
    fn build(items: &[TreeItem], from: usize, depth: u32, open: &[String]) -> (Vec<Node>, usize) {
        let mut out = Vec::new();
        let mut index = from;
        while index < items.len() && items[index].depth >= depth {
            let item = &items[index];
            if item.depth > depth {
                index += 1;
                continue;
            }
            let mut node = Node::new(item.path.clone(), item.name.clone());
            index += 1;
            if item.dir {
                let (children, next) = build(items, index, depth + 1, open);
                node = node
                    .children(children)
                    .folder(true)
                    .expanded(open.contains(&item.path));
                index = next;
            }
            out.push(node);
        }
        (out, index)
    }
    build(items, 0, 0, open).0
}

/// Folders to show open: every one above the open file, so it is visible.
fn open_folders(root: &str, open: &str, items: &[TreeItem]) -> Vec<String> {
    items
        .iter()
        .filter(|item| {
            item.dir && (open.starts_with(&format!("{}/", item.path)) || item.depth == 0)
        })
        .map(|item| item.path.clone())
        .chain(std::iter::once(root.to_string()))
        .collect()
}

fn chosen_file(root: &str, current: &str, items: &[TreeItem]) -> String {
    if items.iter().any(|item| !item.dir && item.path == current) {
        return current.to_string();
    }
    let skill = std::path::Path::new(root)
        .join("SKILL.md")
        .to_string_lossy()
        .into_owned();
    if items.iter().any(|item| item.path == skill) {
        return skill;
    }
    items
        .iter()
        .find(|item| !item.dir)
        .map(|item| item.path.clone())
        .unwrap_or_default()
}

fn relative_label(root: &str, path: &str) -> String {
    std::path::Path::new(path)
        .strip_prefix(root)
        .map(|path| path.to_string_lossy().into_owned())
        .unwrap_or_else(|_| path.to_string())
}

fn clean_output(cache: &mut Option<SharedString>, source: &str) -> SharedString {
    cache
        .get_or_insert_with(|| SharedString::from(ns_ui::strip_ansi(source)))
        .clone()
}

fn split_frontmatter(text: &str) -> (Vec<(String, String)>, String) {
    let normalized = text.replace("\r\n", "\n");
    let Some(rest) = normalized.strip_prefix("---\n") else {
        return (Vec::new(), text.to_string());
    };
    let Some(end) = rest.find("\n---\n") else {
        return (Vec::new(), text.to_string());
    };
    let frontmatter = &rest[..end];
    let body = &rest[end + "\n---\n".len()..];
    let mut rows = Vec::new();
    let mut current: Option<(String, String)> = None;
    for line in frontmatter.lines() {
        let trimmed = line.trim();
        if trimmed.is_empty() {
            continue;
        }
        if let Some((key, value)) = trimmed.split_once(':') {
            if let Some(row) = current.take() {
                rows.push(row);
            }
            current = Some((key.trim().to_string(), value.trim().to_string()));
        } else if let Some((_, value)) = current.as_mut() {
            if !value.is_empty() {
                value.push(' ');
            }
            value.push_str(trimmed);
        }
    }
    if let Some(row) = current {
        rows.push(row);
    }
    (rows, body.to_string())
}

fn markdown_with_metadata(content: &str) -> (Option<Vec<(String, String)>>, String) {
    let (rows, body) = split_frontmatter(content);
    if rows.is_empty() {
        (None, content.to_string())
    } else {
        (Some(rows), body)
    }
}

/// Stop a wheel only while the nested scroller can still move that way.
///
/// GPUI applies the delta first. This bubble listener then keeps the event
/// when the scroller was not already at that end, so the parent stays still.
/// At the end, the event continues and the parent scroller moves.
fn contain_scroll(handle: &ScrollHandle, event: &gpui::ScrollEvent, window: &Window, cx: &mut App) {
    let delta = event.delta.pixel_delta(window.line_height());
    let offset = handle.offset();
    let max = handle.max_offset();
    let (offset, max, delta) = if delta.y.abs() >= delta.x.abs() {
        (f32::from(offset.y), f32::from(max.y), f32::from(delta.y))
    } else {
        (f32::from(offset.x), f32::from(max.x), f32::from(delta.x))
    };
    if wheel_stays(offset, max, delta) {
        cx.stop_propagation();
    }
}

/// Whether a nested scroller should keep this wheel. `offset` is the position
/// after GPUI applied `delta`. Offset is 0 at the start and `-max` at the end.
/// A negative delta moves toward the end.
fn wheel_stays(offset: f32, max: f32, delta: f32) -> bool {
    if delta == 0. || max <= 0. {
        return false;
    }
    let before = offset - delta;
    if delta < 0. {
        before > -max + 0.5
    } else {
        before < -0.5
    }
}

/// Shown until a file of another machine arrives.
const LOADING: &str = "Loading…";

fn read_preview(path: &str) -> String {
    let Ok(meta) = std::fs::metadata(path) else {
        return "Cannot read this path.".into();
    };
    if meta.is_dir() {
        let Ok(read) = std::fs::read_dir(path) else {
            return "Folder.".into();
        };
        let mut names: Vec<String> = read
            .flatten()
            .filter_map(|entry| entry.file_name().into_string().ok())
            .collect();
        names.sort();
        names.truncate(24);
        return if names.is_empty() {
            "Empty folder.".into()
        } else {
            names.join("\n")
        };
    }
    if meta.len() > 512 * 1024 {
        return format!("Binary or large file, {} bytes.", meta.len());
    }
    let Ok(bytes) = std::fs::read(path) else {
        return "Cannot read this file.".into();
    };
    shown_text(&bytes)
}

/// The part of a file the preview shows.
fn shown_text(bytes: &[u8]) -> String {
    if bytes.contains(&0) {
        return format!("Binary file, {} bytes.", bytes.len());
    }
    let mut text = String::from_utf8_lossy(bytes).into_owned();
    // `truncate` panics unless the index is a char boundary. A multibyte
    // character (Vietnamese, an em dash) that straddles byte 8000 used to abort
    // the window on every repaint of that skill.
    const PREVIEW_LIMIT: usize = 8000;
    if text.len() > PREVIEW_LIMIT {
        let mut end = PREVIEW_LIMIT;
        while !text.is_char_boundary(end) {
            end -= 1;
        }
        text.truncate(end);
        text.push_str("\n…");
    }
    if text.is_empty() {
        "Empty file.".into()
    } else {
        text
    }
}

/// The CLI prints `null` for a missing description. `#[serde(default)]` only
/// covers an absent field, so a null must map to the default by hand.
fn null_as_default<'de, D, T>(deserializer: D) -> Result<T, D::Error>
where
    D: serde::Deserializer<'de>,
    T: Default + Deserialize<'de>,
{
    Ok(Option::<T>::deserialize(deserializer)?.unwrap_or_default())
}

/// Parses a `--json` list row by row. A row that does not fit is reported and
/// skipped, so one odd entry never hides the rest of the list.
fn parse_rows<T: serde::de::DeserializeOwned>(
    what: &str,
    stdout: &str,
) -> Result<(Vec<T>, Vec<String>), serde_json::Error> {
    let values: Vec<serde_json::Value> = serde_json::from_str(stdout)?;
    let mut rows = Vec::with_capacity(values.len());
    let mut skipped = Vec::new();
    for value in values {
        let name = value
            .get("key")
            .and_then(|key| key.as_str())
            .unwrap_or("?")
            .to_string();
        match serde_json::from_value::<T>(value) {
            Ok(row) => rows.push(row),
            Err(error) => skipped.push(format!("Skipped {what} {name}: {error}")),
        }
    }
    Ok((rows, skipped))
}

#[derive(Deserialize)]
struct SkillRow {
    key: String,
    #[serde(default, deserialize_with = "null_as_default")]
    display_name: String,
    #[serde(default, deserialize_with = "null_as_default")]
    description: String,
    #[serde(default, deserialize_with = "null_as_default")]
    presence: Vec<SkillPresence>,
    #[serde(default)]
    mismatch: bool,
    /// `"remote"` or `"local"`. A binary from before the skills.sh backend
    /// omits all three fields, and a skill with no lock entry is local.
    #[serde(default)]
    origin: Option<String>,
    #[serde(default)]
    source: Option<String>,
    #[serde(default)]
    source_type: Option<String>,
}

#[derive(Deserialize)]
struct SkillPresence {
    agent: String,
    #[serde(default)]
    path: String,
    #[serde(default)]
    content_hash: String,
}

#[derive(Deserialize)]
struct McpRow {
    key: String,
    #[serde(default)]
    presence: Vec<McpPresence>,
    #[serde(default)]
    mismatch: bool,
    #[serde(default)]
    source: Option<String>,
    #[serde(default)]
    source_type: Option<String>,
    #[serde(default)]
    source_version: Option<String>,
    /// Live probe results from `synca mcp probe`. All default for an old CLI.
    #[serde(default)]
    tokens: Option<u64>,
    #[serde(default)]
    probed_at: Option<String>,
    #[serde(default)]
    probe_ok: Option<bool>,
    #[serde(default)]
    probe_error: Option<String>,
}

#[derive(Deserialize)]
struct McpPresence {
    agent: String,
    #[serde(default)]
    path: String,
    #[serde(default)]
    fingerprint: String,
    #[serde(default)]
    normalized: Option<serde_json::Value>,
}

/// The MCP badge follows the transport: a server reached over HTTP or SSE is
/// remote, a stdio command is local. A row without a normalized config (an old
/// binary) stays local.
fn mcp_origin(row: &McpRow) -> engine::Origin {
    let transport = row
        .presence
        .iter()
        .find(|item| item.agent == engine::CANONICAL_AGENT)
        .or_else(|| row.presence.first())
        .and_then(|item| item.normalized.as_ref())
        .and_then(|value| value.get("transport"))
        .and_then(|value| value.as_str())
        .map(str::to_ascii_lowercase);
    match transport.as_deref() {
        Some("http") | Some("sse") => engine::Origin::Remote,
        _ => engine::Origin::Local,
    }
}

/// Quotes one argv part so `ParseCommandLine` splits it back exactly. Bare
/// when there is nothing to quote, single-quoted otherwise.
fn shell_quote(part: &str) -> String {
    if !part.is_empty()
        && part
            .chars()
            .all(|c| c.is_ascii_alphanumeric() || "-_./:=@%^+,".contains(c))
    {
        return part.to_string();
    }
    // ParseCommandLine has no escapes: a quote goes between double quotes.
    format!("'{}'", part.replace('\'', "'\"'\"'"))
}

/// Parses multiline `KEY=VALUE` lines for the install form. Blank lines and
/// `#` comments are skipped; the error names the offending line number.
fn parse_key_lines(label: &str, text: &str) -> Result<Vec<(String, String)>, String> {
    let mut pairs = Vec::new();
    for (offset, line) in text.lines().enumerate() {
        let line = line.trim();
        if line.is_empty() || line.starts_with('#') {
            continue;
        }
        let Some((name, value)) = line.split_once('=') else {
            return Err(format!("{label} line {}: expected KEY=VALUE", offset + 1));
        };
        let name = name.trim();
        if name.is_empty() {
            return Err(format!(
                "{label} line {}: the name before '=' is empty",
                offset + 1
            ));
        }
        pairs.push((name.to_string(), value.trim().to_string()));
    }
    Ok(pairs)
}

/// The install-form fields parsed out of pasted MCP JSON.
struct McpImport {
    name: String,
    transport: String,
    url: Option<String>,
    command: Option<String>,
    env: String,
    headers: String,
    enabled: Option<bool>,
}

/// A JSON value as the CLI reads it from a config: numbers and booleans keep
/// their text.
fn scalar_text(value: &serde_json::Value) -> Option<String> {
    match value {
        serde_json::Value::String(text) => Some(text.clone()),
        serde_json::Value::Number(number) => Some(number.to_string()),
        serde_json::Value::Bool(flag) => Some(flag.to_string()),
        _ => None,
    }
}

/// Parses pasted MCP JSON into form fields. A declared `remote` says nothing
/// about http vs sse, so the URL decides: `/sse` is SSE, anything else http.
/// A command without a URL is stdio.
fn parse_json_mcp(raw: &str) -> Result<McpImport, String> {
    let value: serde_json::Value =
        serde_json::from_str(raw.trim()).map_err(|error| format!("Invalid MCP JSON: {error}"))?;
    let root = value
        .get("mcpServers")
        .and_then(|value| value.as_object())
        .and_then(|servers| servers.values().next())
        .unwrap_or(&value);
    let name = root
        .get("name")
        .and_then(|value| value.as_str())
        .or_else(|| {
            value
                .get("mcpServers")
                .and_then(|value| value.as_object())
                .and_then(|servers| servers.keys().next())
                .map(|value| value.as_str())
        })
        .ok_or_else(|| "MCP JSON needs a name or an mcpServers key.".to_string())?;
    let url = ["url", "serverUrl", "httpUrl"].iter().find_map(|key| {
        root.get(*key)
            .and_then(|value| value.as_str())
            .map(str::trim)
            .filter(|value| !value.is_empty())
    });
    let command: Option<Vec<String>> = match root.get("command") {
        Some(serde_json::Value::Array(items)) => {
            let parts: Vec<String> = items.iter().filter_map(scalar_text).collect();
            (!parts.is_empty()).then_some(parts)
        }
        Some(serde_json::Value::String(text)) if !text.trim().is_empty() => {
            Some(vec![text.clone()])
        }
        _ => None,
    };
    let args: Vec<String> = root
        .get("args")
        .and_then(|value| value.as_array())
        .map(|values| values.iter().filter_map(scalar_text).collect())
        .unwrap_or_default();
    let heuristic = |url: Option<&str>| match url {
        Some(url) if url.trim_end_matches('/').ends_with("/sse") => "sse",
        Some(_) => "http",
        None => "stdio",
    };
    let transport = match root
        .get("transport")
        .or_else(|| root.get("type"))
        .and_then(|value| value.as_str())
        .map(str::to_lowercase)
    {
        Some(declared) if declared == "remote" => heuristic(url).to_string(),
        Some(declared) => declared,
        None => match (&command, url) {
            (Some(_), _) => "stdio".to_string(),
            (None, _) => heuristic(url).to_string(),
        },
    };
    let object_lines = |keys: &[&str]| -> String {
        keys.iter()
            .find_map(|key| {
                root.get(*key)
                    .and_then(|value| value.as_object())
                    .map(|map| {
                        map.iter()
                            .filter_map(|(name, value)| {
                                scalar_text(value).map(|value| format!("{name}={value}"))
                            })
                            .collect::<Vec<_>>()
                            .join("\n")
                    })
            })
            .unwrap_or_default()
    };
    Ok(McpImport {
        name: name.to_string(),
        transport,
        url: url.map(str::to_string),
        command: command.map(|parts| {
            let mut quoted: Vec<String> = parts.iter().map(|part| shell_quote(part)).collect();
            quoted.extend(args.iter().map(|arg| shell_quote(arg)));
            quoted.join(" ")
        }),
        env: object_lines(&["env", "environment"]),
        headers: object_lines(&["headers"]),
        enabled: root.get("enabled").and_then(|value| value.as_bool()),
    })
}

/// The server spec from the hub's normalized config, or the first agent that
/// reported one. Values are already masked by the CLI; only names are shown.
fn mcp_server_spec(row: &McpRow) -> Option<ServerSpec> {
    let normalized = row
        .presence
        .iter()
        .find(|item| item.agent == engine::CANONICAL_AGENT)
        .or_else(|| row.presence.first())?
        .normalized
        .as_ref()?;
    let transport = normalized
        .get("transport")
        .and_then(|value| value.as_str())
        .map(|value| value.to_ascii_lowercase());
    let command: Option<Vec<String>> = normalized
        .get("command")
        .and_then(|value| value.as_array())
        .map(|items| {
            items
                .iter()
                .filter_map(|item| item.as_str())
                .map(str::to_string)
                .collect()
        });
    let command = command.filter(|parts| !parts.is_empty());
    let url = normalized
        .get("url")
        .and_then(|value| value.as_str())
        .filter(|value| !value.trim().is_empty())
        .map(str::to_string);
    let endpoint = match (&command, &url) {
        (Some(parts), _) => Some(parts.join(" ")),
        (None, Some(url)) => Some(url.clone()),
        _ => None,
    };
    let names = |key: &str| -> Vec<String> {
        normalized
            .get(key)
            .and_then(|value| value.as_array())
            .map(|items| {
                items
                    .iter()
                    .filter_map(|item| item.as_str())
                    .map(str::to_string)
                    .collect()
            })
            .unwrap_or_default()
    };
    Some(ServerSpec {
        transport,
        endpoint,
        enabled: normalized.get("enabled").and_then(|value| value.as_bool()),
        env_keys: names("env_keys"),
        header_keys: names("header_keys"),
    })
}

/// A hash the CLI can compare. `dangling` and `missing` mean the link or its
/// `SKILL.md` could not be read, so neither matches anything.
fn hash_known(hash: &str) -> bool {
    !hash.is_empty() && hash != "dangling" && hash != "missing"
}

/// Agent links and the hub for one row. The hub stays out of `links`, and a
/// link's state is unknown when the hub side has no hash to compare.
fn agent_links(
    hashes: impl Iterator<Item = (String, String, String)>,
) -> (Vec<AgentLink>, Option<String>, Option<usize>) {
    let rows: Vec<(String, String, String)> = hashes.collect();
    let hub_hash = rows
        .iter()
        .find(|(agent, _, _)| agent == engine::CANONICAL_AGENT)
        .map(|(_, _, hash)| hash.clone())
        .filter(|hash| hash_known(hash));
    let hub_path = rows
        .iter()
        .find(|(agent, _, _)| agent == engine::CANONICAL_AGENT)
        .map(|(_, path, _)| path.clone())
        .filter(|path| !path.is_empty());
    let mut links = Vec::new();
    let mut synced = 0;
    for (agent, path, hash) in rows {
        if agent == engine::CANONICAL_AGENT || engine::retired_agent(&agent) {
            continue;
        }
        let state = hub_hash
            .as_ref()
            .map(|hub| hash_known(&hash) && &hash == hub);
        if state == Some(true) {
            synced += 1;
        }
        links.push(AgentLink {
            agent,
            path,
            synced: state,
        });
    }
    (links, hub_path, hub_hash.map(|_| synced))
}

/// The `SKILL.md` a skill's size is taken from.
fn skill_main(hub: Option<&str>, links: &[AgentLink]) -> Option<String> {
    let dir = hub
        .filter(|dir| !dir.is_empty())
        .or_else(|| links.first().map(|link| link.path.as_str()))?;
    Some(format!("{}/SKILL.md", dir.trim_end_matches('/')))
}

fn mcp_tokens(normalized: Option<&serde_json::Value>) -> Option<usize> {
    let bytes = serde_json::to_string(normalized?).ok()?.len();
    Some(bytes / 4)
}

/// Probed tokens when a matching probe cache entry exists, else the config
/// JSON estimate. A failed probe falls back to the estimate and carries the
/// error for the tooltip. `(tokens, probed_at, probe_error)`.
fn mcp_row_tokens(row: &McpRow) -> (Option<usize>, Option<String>, Option<String>) {
    let estimate = {
        let preferred = row
            .presence
            .iter()
            .find(|item| item.agent == engine::CANONICAL_AGENT)
            .and_then(|item| item.normalized.as_ref());
        let value = preferred.or_else(|| {
            row.presence
                .iter()
                .find_map(|item| item.normalized.as_ref())
        });
        mcp_tokens(value)
    };
    match (row.probe_ok, row.tokens) {
        (Some(true), Some(tokens)) => (Some(tokens as usize), row.probed_at.clone(), None),
        (Some(false), _) => (estimate, row.probed_at.clone(), row.probe_error.clone()),
        _ => (estimate, None, None),
    }
}

/// Whether an entry's token number came from a live server probe.
fn tokens_probed(entry: &Entry) -> bool {
    entry.kind == Kind::Mcp && entry.probed_at.is_some() && entry.probe_error.is_none()
}

/// Where a probe ran, the server, and why it failed. The server is empty when
/// the probe command itself failed.
type ProbeFailures = BTreeSet<(String, String, String)>;

#[derive(Debug, PartialEq)]
enum ProbeNews {
    /// Something broke that was not shown yet, or the person asked.
    Failure,
    Result,
    /// Only failures that were already shown.
    Known,
}

/// What a finished probe has to tell. A server that answers, or a probe the
/// person asked for, forgets what was shown about it.
fn probe_news(
    shown: &mut ProbeFailures,
    place: &str,
    rows: &[engine::McpProbeRow],
    asked: bool,
) -> ProbeNews {
    // The command ran, so what it said when it could not is over.
    shown.retain(|(at, key, _)| at != place || !key.is_empty());
    let (mut failed, mut news) = (false, false);
    for row in rows.iter().filter(|row| !row.skipped) {
        let id = (place.to_string(), row.key.clone(), row.error.clone());
        if asked || row.ok {
            shown.retain(|(at, key, _)| at != place || *key != row.key);
        }
        if !row.ok {
            failed = true;
            news |= !shown.contains(&id);
            shown.retain(|(at, key, _)| at != place || *key != row.key);
            shown.insert(id);
        }
    }
    match (failed, news) {
        (false, _) => ProbeNews::Result,
        (true, true) => ProbeNews::Failure,
        (true, false) => ProbeNews::Known,
    }
}

/// The MCP keys a load left without a measured token count: never probed,
/// config present (a probe of these records a cache entry), and enabled. The
/// probe cache holds failures too, so the list shrinks to nothing and the
/// auto probe stops.
fn auto_probe_keys(entries: &[Entry]) -> Vec<String> {
    entries
        .iter()
        .filter(|entry| {
            entry.kind == Kind::Mcp
                && entry.probed_at.is_none()
                && entry.tokens.is_some()
                && entry.server.as_ref().and_then(|spec| spec.enabled) != Some(false)
        })
        .map(|entry| entry.key.clone())
        .collect()
}

/// The tooltip of a token number. Points unprobed MCPs at the probe action.
fn tokens_tip(entry: &Entry) -> String {
    match entry.kind {
        Kind::Skill => "Estimated tokens: SKILL.md bytes / 4.".to_string(),
        Kind::Mcp => {
            if let Some(error) = &entry.probe_error {
                return format!(
                    "Probe failed ({error}); showing the config JSON bytes / 4 estimate."
                );
            }
            if tokens_probed(entry) {
                let ago = entry
                    .probed_at
                    .as_deref()
                    .and_then(engine::probe_age)
                    .map(|ago| format!(" Probed {ago}."))
                    .unwrap_or_default();
                format!(
                    "Measured from the server: tool, resource and prompt definitions, serialized as JSON, bytes / 4.{ago}"
                )
            } else {
                "Estimated tokens: the server's config JSON bytes / 4. Right-click the row and choose Probe tokens for the real cost."
                    .to_string()
            }
        }
    }
}

fn entry_sync_label(entry: &Entry) -> SharedString {
    match entry.synced {
        Some(synced) => SharedString::from(format!("{synced}/{}", entry.links.len())),
        None => SharedString::from("—"),
    }
}

/// The detail card's phrasing of the same counter: "5 of 6", or a dash when
/// the CLI gave no hub hash to compare against.
fn synced_agents_label(entry: &Entry) -> String {
    let total = entry.links.len();
    match entry.synced {
        Some(synced) if total > 0 => format!("{synced} of {total}"),
        _ => "—".to_string(),
    }
}

fn entry_tokens_label(entry: &Entry) -> SharedString {
    entry
        .tokens
        .map(|tokens| SharedString::from(format_tokens(tokens)))
        .unwrap_or_else(|| SharedString::from("—"))
}

fn entry_sync_tip(entry: &Entry) -> String {
    match (entry.synced, entry.links.len()) {
        (Some(synced), links) => format!("{synced} of {links} agents match the hub"),
        (None, 0) => "No agent links".into(),
        (None, _) => "Agent sync unknown (the CLI gave no hub hash)".into(),
    }
}

/// The entries, and one line per CLI call that failed. A failure used to become
/// a fake row; it is now reported to the caller, which toasts it.
fn load_entries(
    machine: Option<&Machine>,
    scope: Scope,
    dir: Option<&str>,
    _disabled: &[String],
) -> (Vec<Entry>, Vec<String>) {
    let mut errors = Vec::new();
    let Ok(scope_args) = engine::scope_args(scope, dir) else {
        return (Vec::new(), errors);
    };
    let mut skills_args = vec!["skills".into(), "list".into()];
    skills_args.extend(scope_args.iter().cloned());
    skills_args.push("--json".into());
    let mut mcp_args = vec!["mcp".into(), "list".into()];
    mcp_args.extend(scope_args);
    mcp_args.push("--json".into());
    let skills = ns_ui::run_tool_on(machine, "synca", &skills_args);
    let mcps = ns_ui::run_tool_on(machine, "synca", &mcp_args);
    let mut entries: Vec<Entry> = Vec::new();
    let mut mains: Vec<(usize, String)> = Vec::new();
    match parse_rows::<SkillRow>("skill", &skills.stdout) {
        Ok((rows, skipped)) => {
            errors.extend(skipped);
            for row in rows {
                let (links, hub_path, synced) = agent_links(row.presence.iter().map(|item| {
                    (
                        item.agent.clone(),
                        item.path.clone(),
                        item.content_hash.clone(),
                    )
                }));
                let main = skill_main(hub_path.as_deref(), &links);
                let tokens = match machine {
                    None => main
                        .and_then(|file| std::fs::metadata(file).ok())
                        .map(|meta| meta.len() as usize / 4),
                    // Sized below, all in one go.
                    Some(_) => {
                        mains.extend(main.map(|file| (entries.len(), file)));
                        None
                    }
                };
                let title = if row.display_name.is_empty() {
                    row.key.clone()
                } else {
                    row.display_name
                };
                entries.push(Entry {
                    kind: Kind::Skill,
                    key: row.key,
                    title,
                    description: row.description,
                    paths: row
                        .presence
                        .iter()
                        .map(|item| item.path.clone())
                        .filter(|path| !path.is_empty())
                        .collect(),
                    links,
                    synced,
                    tokens,
                    mismatch: row.mismatch,
                    origin: engine::Origin::from_field(row.origin.as_deref()),
                    source: row.source.filter(|text| !text.trim().is_empty()),
                    source_type: row.source_type.filter(|text| !text.trim().is_empty()),
                    source_version: None,
                    probed_at: None,
                    probe_error: None,
                    server: None,
                });
            }
        }
        Err(_) => {
            if !skills.stdout.trim().is_empty() || !skills.ok {
                errors.push(list_failure("skills", &skills));
            }
        }
    }
    match parse_rows::<McpRow>("mcp", &mcps.stdout) {
        Ok((rows, skipped)) => {
            errors.extend(skipped);
            for row in rows {
                let (tokens, probed_at, probe_error) = mcp_row_tokens(&row);
                let (links, _, synced) = agent_links(row.presence.iter().map(|item| {
                    (
                        item.agent.clone(),
                        item.path.clone(),
                        item.fingerprint.clone(),
                    )
                }));
                entries.push(Entry {
                    kind: Kind::Mcp,
                    key: row.key.clone(),
                    title: row.key.clone(),
                    description: String::new(),
                    paths: row
                        .presence
                        .iter()
                        .map(|item| item.path.clone())
                        .filter(|path| !path.is_empty())
                        .collect(),
                    links,
                    synced,
                    tokens,
                    probed_at,
                    probe_error,
                    mismatch: row.mismatch,
                    origin: mcp_origin(&row),
                    source: row.source.clone(),
                    source_type: row.source_type.clone(),
                    source_version: row.source_version.clone(),
                    server: mcp_server_spec(&row),
                });
            }
        }
        Err(_) => {
            if !mcps.stdout.trim().is_empty() || !mcps.ok {
                errors.push(list_failure("mcp", &mcps));
            }
        }
    }
    if let Some(machine) = machine {
        let files: Vec<String> = mains.iter().map(|(_, file)| file.clone()).collect();
        for ((index, _), size) in mains.iter().zip(remote::sizes(machine, &files)) {
            entries[*index].tokens = size.map(|bytes| bytes as usize / 4);
        }
    }
    (entries, errors)
}

/// The toast line for a list call that failed or printed something that is not JSON.
fn list_failure(what: &str, result: &ns_ui::ToolResult) -> String {
    let text = result.text();
    if text.starts_with("could not run ") {
        return "Failed to run the synca CLI. Install it, then press Reload.".into();
    }
    let detail = if text.trim().is_empty() {
        "no output".to_string()
    } else {
        engine::failure_message(&text)
    };
    format!("Failed to load {what}: {detail}")
}

fn stored_panel() -> Panel {
    let activity = engine::read_flag("synca.showActivity");
    let settings = engine::read_flag("synca.showSettings");
    if activity {
        if settings {
            engine::write_flag("synca.showSettings", false);
        }
        Panel::Activity
    } else if settings {
        Panel::Settings
    } else {
        Panel::Closed
    }
}

/// Keys of the bulk selection of one kind, in sidebar order.
fn keys_for_kind(entries: &[Entry], bulk: &BTreeSet<usize>, kind: Kind) -> Vec<String> {
    bulk.iter()
        .filter(|index| entries.get(**index).is_some_and(|entry| entry.kind == kind))
        .map(|index| entries[*index].key.clone())
        .collect()
}

/// Keys among `keys` that an update can refresh: remote skills, and MCP
/// servers with a recorded registry source — the detail pane's Update rule.
/// A mixed selection updates only the entries that qualify.
fn updatable_keys(entries: &[Entry], keys: &[String], kind: Kind) -> Vec<String> {
    keys.iter()
        .filter(|key| {
            entries.iter().any(|candidate| {
                candidate.key == **key
                    && candidate.kind == kind
                    && candidate.origin == engine::Origin::Remote
                    && (kind == Kind::Skill || candidate.source.is_some())
            })
        })
        .cloned()
        .collect()
}

/// The column head's label.
fn sort_name(column: SortColumn) -> &'static str {
    match column {
        SortColumn::Name => "Name",
        SortColumn::Origin => "Origin",
        SortColumn::Sync => "Sync",
        SortColumn::Tokens => "Tokens",
        SortColumn::None => "",
    }
}

fn sort_tip(column: SortColumn, sort: ListSort, kind: Kind) -> String {
    let name = match column {
        SortColumn::Name => "name",
        SortColumn::Origin => "origin",
        SortColumn::Sync => "synced agents",
        SortColumn::Tokens => "estimated tokens",
        SortColumn::None => "order",
    };
    if column == SortColumn::Origin && sort.column != column {
        let semantics = match kind {
            Kind::Skill => {
                "Remote: installed from skills.sh or another remote source. Local: installed from a folder."
            }
            Kind::Mcp => {
                "Remote: reaches the server over HTTP(S). Local: runs a local command (stdio)."
            }
        };
        return format!("Sort by {name}. {semantics}");
    }
    if sort.column != column {
        format!("Sort by {name}")
    } else if sort.ascending {
        format!("Sorted by {name}, ascending. Click to reverse.")
    } else {
        format!("Sorted by {name}, descending. Click to restore load order.")
    }
}

/// True while the editor column is showing a skill or MCP. The sidebar paints
/// its selection only then. Settings and Activity replace that page. A plan
/// dialog leaves the skill in place. The stored selection is unchanged.
fn sidebar_paints_entry_focus(
    route: Route,
    panel_open: bool,
    compact: bool,
    detail_pane: bool,
) -> bool {
    !panel_open && matches!(route, Route::List | Route::Plan) && (!compact || detail_pane)
}

/// The slice of a group's rows that intersects the scroll viewport, padded by
/// [`ROW_OVERSCAN`]. An unknown viewport height (before the first layout)
/// keeps every row.
fn rows_in_view(count: usize, top: f32, view: f32, seen: f32) -> std::ops::Range<usize> {
    if count == 0 || view <= 0. {
        return 0..count;
    }
    let first = ((seen - ROW_OVERSCAN - top) / SIDEBAR_ROW_H)
        .floor()
        .clamp(0., count as f32) as usize;
    let last = ((seen + view + ROW_OVERSCAN - top) / SIDEBAR_ROW_H)
        .ceil()
        .clamp(first as f32, count as f32) as usize;
    first..last
}

/// The reference the cache replaces: the per-frame computation this window
/// ran on every render before caching, kept for the equivalence tests.
#[cfg(test)]
fn inventory_rows(entries: &[Entry], kind: Kind, query: &str) -> (String, Vec<usize>, usize) {
    let needle = query.trim().to_lowercase();
    let shown: Vec<usize> = entries
        .iter()
        .enumerate()
        .filter(|(_, entry)| entry.kind == kind && entry_matches(entry, &needle))
        .map(|(index, _)| index)
        .collect();
    let stale = shown
        .iter()
        .filter(|index| entries[**index].mismatch)
        .count();
    (needle, shown, stale)
}

fn inventory_row_meta(entry: &Entry, status: &'static str) -> SharedString {
    let place = entry
        .paths
        .first()
        .map(|path| ns_ui::display_path(path))
        .unwrap_or_default();
    let mut parts = vec![status.to_string(), entry_sync_tip(entry)];
    if let Some(tokens) = entry.tokens {
        let kind = if tokens_probed(entry) {
            "probed"
        } else {
            "estimated"
        };
        parts.push(format!("{} tokens ({kind})", format_tokens(tokens)));
    }
    if !place.is_empty() {
        parts.push(place);
    }
    SharedString::from(parts.join(" · "))
}

/// Reference matching for the equivalence tests: the per-entry check the
/// pre-lowercased [`entry_matches_key`] replaces.
#[cfg(test)]
fn entry_matches(entry: &Entry, needle: &str) -> bool {
    needle.is_empty()
        || entry.title.to_lowercase().contains(needle)
        || entry.key.to_lowercase().contains(needle)
}

/// Reference sidebar order for the equivalence tests.
#[cfg(test)]
fn visible_entries(entries: &[Entry], query: &str) -> Vec<usize> {
    let needle = query.trim().to_lowercase();
    let mut out = Vec::new();
    for kind in [Kind::Skill, Kind::Mcp] {
        for (index, entry) in entries.iter().enumerate() {
            if entry.kind == kind && entry_matches(entry, &needle) {
                out.push(index);
            }
        }
    }
    out
}

/// Reference geometry for the equivalence tests: where the row for `target`
/// sits, from the top of the list content.
#[cfg(test)]
fn row_top(entries: &[Entry], query: &str, target: usize) -> f32 {
    let needle = query.trim().to_lowercase();
    let mut y = 0.;
    for kind in [Kind::Skill, Kind::Mcp] {
        y += SIDEBAR_SECTION_H;
        let rows: Vec<usize> = entries
            .iter()
            .enumerate()
            .filter(|(_, entry)| entry.kind == kind && entry_matches(entry, &needle))
            .map(|(index, _)| index)
            .collect();
        if rows.is_empty() {
            y += SIDEBAR_ROW_H;
            continue;
        }
        y += TABLE_HEAD_H;
        if let Some(pos) = rows.iter().position(|index| *index == target) {
            return y + pos as f32 * SIDEBAR_ROW_H;
        }
        y += rows.len() as f32 * SIDEBAR_ROW_H;
    }
    y
}

fn main() {
    ns_ui::use_tint(ns_ui::Tint::Synca);
    #[cfg(feature = "devtools")]
    ns_ui::open_dev("Synca", SyncaWindow::new);
    #[cfg(not(feature = "devtools"))]
    ns_ui::open("Synca", SyncaWindow::new);
}

/// Names `dev` handles. `spec()` lists these, and the match fallthrough checks them.
#[cfg(feature = "devtools")]
const DEV_COMMANDS: &[&str] = &[
    "install",
    "close",
    "preview",
    "apply",
    "ask",
    "confirm",
    "key",
    "drag",
    "tab",
    "select",
    "menu",
    "state",
    "scope",
    "fail",
    "panel",
    "mcp",
    "mcp-update",
    "registry",
    "mcpreg",
    "providers",
    "updates",
    "perf",
    "sidebar",
    "theme",
    "pointer",
];

#[cfg(feature = "devtools")]
struct SyncaSelection<'a> {
    index: usize,
    key: &'a str,
    kind: &'a str,
    /// `remote` or `local`: a skill's source, an MCP server's transport.
    origin: Option<&'a str>,
    /// The MCP transport (`http`, `sse`, `stdio`); skills have none.
    transport: Option<&'a str>,
    /// The recorded source (`owner/repo`, registry name) and its version.
    source: Option<&'a str>,
    source_version: Option<&'a str>,
}

#[cfg(feature = "devtools")]
struct SyncaDevState<'a> {
    scope: &'a str,
    selected: Option<usize>,
    selection_rows: Vec<usize>,
    entries: usize,
    project: Option<&'a str>,
    query: &'a str,
    screen: &'a str,
    selection: Option<SyncaSelection<'a>>,
    busy: bool,
    status_bar: &'a str,
    failures: usize,
    registry: serde_json::Value,
    mcp_registry: serde_json::Value,
    providers: serde_json::Value,
    plan: Option<serde_json::Value>,
    sidebar_width: f32,
    list_height: f32,
}

#[cfg(feature = "devtools")]
fn synca_screen(panel: Panel, route: Route, install: Option<InstallTab>) -> &'static str {
    match install {
        Some(InstallTab::Registry) => return "registry",
        Some(_) => return "install",
        None => {}
    }
    match panel {
        Panel::Activity => "activity",
        Panel::Settings => "settings",
        Panel::Closed => match route {
            Route::List => "list",
            Route::Plan => "plan",
            Route::Update => "update",
        },
    }
}

#[cfg(feature = "devtools")]
fn synca_state_value(state: &SyncaDevState<'_>) -> serde_json::Value {
    let selection = state.selection.as_ref().map(|item| {
        serde_json::json!({
            "index": item.index,
            "key": item.key,
            "kind": item.kind,
            "origin": item.origin,
            "transport": item.transport,
            "source": item.source,
            "source_version": item.source_version,
        })
    });
    serde_json::json!({
        "scope": state.scope,
        "selected": state.selected,
        "selection_rows": state.selection_rows,
        "entries": state.entries,
        "project": state.project,
        "query": state.query,
        "screen": state.screen,
        "selection": selection,
        "busy": state.busy,
        "statusBar": state.status_bar,
        "failures": state.failures,
        "registry": state.registry,
        "mcpRegistry": state.mcp_registry,
        "providers": state.providers,
        "plan": state.plan,
        "sidebarWidth": state.sidebar_width,
        "listHeight": state.list_height,
    })
}

#[cfg(feature = "devtools")]
fn synca_state_schema() -> serde_json::Value {
    ns_ui::state_schema(
        serde_json::json!({
            "scope": {"type": "string", "enum": ["user", "workspace"]},
            "selected": {"type": ["integer", "null"], "minimum": 0},
            "selection_rows": {"type": "array", "items": {"type": "integer", "minimum": 0}},
            "entries": {"type": "integer", "minimum": 0},
            "project": {"type": ["string", "null"]},
            "query": {"type": "string"},
            "statusBar": {"type": "string"},
            "failures": {"type": "integer", "minimum": 0},
            "registry": {
                "type": "object",
                "properties": {
                    "open": {"type": "boolean"},
                    "view": {"enum": ["search", "trending", "hot", "all-time", "official", "repo"]},
                    "query": {"type": "string"},
                    "repo": {"type": "string"},
                    "status": {"enum": ["idle", "loading", "ready", "error"]},
                    "error": {"type": ["string", "null"]},
                    "count": {"type": "integer", "minimum": 0},
                    "total": {"type": "integer", "minimum": 0},
                    "page": {"type": "integer", "minimum": 0},
                    "has_more": {"type": "boolean"},
                    "loading_more": {"type": "boolean"},
                    "summary": {"type": "string"},
                    "selected": {"type": ["string", "null"]},
                    "detail": {"type": "object"},
                    "seq": {"type": "integer", "minimum": 0}
                }
            },
            "mcpRegistry": {
                "type": "object",
                "properties": {
                    "open": {"type": "boolean"},
                    "view": {"enum": ["search", "browse"]},
                    "query": {"type": "string"},
                    "status": {"enum": ["idle", "loading", "ready", "error"]},
                    "error": {"type": ["string", "null"]},
                    "count": {"type": "integer", "minimum": 0},
                    "summary": {"type": "string"},
                    "selected": {"type": ["string", "null"]},
                    "detail": {"type": "object"},
                    "has_more": {"type": "boolean"},
                    "loading_more": {"type": "boolean"},
                    "seq": {"type": "integer", "minimum": 0}
                }
            },
            "providers": {
                "type": "object",
                "properties": {
                    "open": {"type": "boolean"},
                    "status": {"enum": ["idle", "loading", "ready", "error"]},
                    "error": {"type": ["string", "null"]},
                    "query": {"type": "string"},
                    "sort": {"type": "string"},
                    "count": {"type": "integer", "minimum": 0},
                    "managed": {"type": "integer", "minimum": 0},
                    "present": {"type": "integer", "minimum": 0},
                    "shown": {"type": "integer", "minimum": 0},
                    "scope": {"enum": ["user", "project"]},
                    "fallback": {"type": "boolean"},
                    "seq": {"type": "integer", "minimum": 0}
                }
            },
            "plan": {
                "type": ["object", "null"],
                "properties": {
                    "title": {"type": "string"},
                    "actions": {"type": "integer", "minimum": 0},
                    "notes": {"type": "array", "items": {"type": "string"}}
                }
            },
            "sidebarWidth": {"type": "number", "minimum": 240, "maximum": 560},
            "listHeight": {"type": "number", "minimum": 0}
        }),
        &[
            "scope",
            "selected",
            "selection_rows",
            "entries",
            "project",
            "query",
            "registry",
            "mcpRegistry",
            "providers",
            "sidebarWidth",
            "listHeight",
        ],
    )
}

/// Press, drag, and release inside the window. Points are window coordinates.
/// A few moves with the button held keep a selection alive as the pointer
/// crosses from one markdown block into the next.
#[cfg(feature = "devtools")]
fn dispatch_dev_drag(window: &mut Window, drag: (f32, f32, f32, f32), cx: &mut App) {
    use gpui::{
        MouseButton, MouseDownEvent, MouseMoveEvent, MouseUpEvent, PlatformInput, point, px,
    };
    let (x, y, to_x, to_y) = drag;
    let at = |fx: f32, fy: f32| point(px(fx), px(fy));
    // Small steps: a drag only starts once the pointer leaves its press point,
    // so coarse steps would swallow part of the movement.
    let steps = 24;
    // Hover the start point first: element drags only start when the pressed
    // hitbox is hovered, and hit tests read the last move position.
    let _ = window.dispatch_event(
        PlatformInput::MouseMove(MouseMoveEvent {
            position: at(x, y),
            pressed_button: None,
            modifiers: Default::default(),
        }),
        cx,
    );
    let _ = window.dispatch_event(
        PlatformInput::MouseDown(MouseDownEvent {
            button: MouseButton::Left,
            position: at(x, y),
            modifiers: Default::default(),
            click_count: 1,
            first_mouse: false,
        }),
        cx,
    );
    for step in 1..=steps {
        let t = step as f32 / steps as f32;
        let _ = window.dispatch_event(
            PlatformInput::MouseMove(MouseMoveEvent {
                position: at(x + (to_x - x) * t, y + (to_y - y) * t),
                pressed_button: Some(MouseButton::Left),
                modifiers: Default::default(),
            }),
            cx,
        );
    }
    let _ = window.dispatch_event(
        PlatformInput::MouseUp(MouseUpEvent {
            button: MouseButton::Left,
            position: at(to_x, to_y),
            modifiers: Default::default(),
            click_count: 1,
        }),
        cx,
    );
}

/// What the pointer does at a point inside the window.
#[cfg(feature = "devtools")]
#[derive(Clone, Copy)]
enum Pointer {
    Move,
    Click,
    RightClick,
    /// Points the content moves; negative goes down the page.
    Wheel(f32),
}

/// Sends the event into this window only; the real mouse is not touched.
#[cfg(feature = "devtools")]
fn dispatch_dev_pointer(window: &mut Window, (kind, x, y): (Pointer, f32, f32), cx: &mut App) {
    use gpui::{
        MouseButton, MouseDownEvent, MouseMoveEvent, MouseUpEvent, PlatformInput, ScrollDelta,
        ScrollEvent, point,
    };
    let position = point(px(x), px(y));
    let _ = window.dispatch_event(
        PlatformInput::MouseMove(MouseMoveEvent {
            position,
            pressed_button: None,
            modifiers: Default::default(),
        }),
        cx,
    );
    let button = match kind {
        Pointer::Move => return,
        Pointer::Wheel(dy) => {
            let _ = window.dispatch_event(
                PlatformInput::Scroll(ScrollEvent {
                    position,
                    delta: ScrollDelta::Pixels(point(px(0.), px(dy))),
                    ..Default::default()
                }),
                cx,
            );
            return;
        }
        Pointer::Click => MouseButton::Left,
        Pointer::RightClick => MouseButton::Right,
    };
    let _ = window.dispatch_event(
        PlatformInput::MouseDown(MouseDownEvent {
            button,
            position,
            modifiers: Default::default(),
            click_count: 1,
            first_mouse: false,
        }),
        cx,
    );
    let _ = window.dispatch_event(
        PlatformInput::MouseUp(MouseUpEvent {
            button,
            position,
            modifiers: Default::default(),
            click_count: 1,
        }),
        cx,
    );
}

#[cfg(feature = "devtools")]
fn dev_commands() -> Vec<ns_ui::DevCommand> {
    vec![
        ns_ui::DevCommand::new("install", "Open the Install dialog on the Skill tab.", true).arg(
            "source",
            "string",
            false,
            "\"local\", \"remote\", or \"skills-sh\". Default local.",
        ),
        ns_ui::DevCommand::new("close", "Close the Install dialog.", true),
        ns_ui::DevCommand::new(
            "preview",
            "Press Preview on the Skill or MCP form, or Install on the selected registry result, of the open Install dialog. A dry run.",
            true,
        )
        .arg("source", "string", false, "Skill form only: what to type as the source first."),
        ns_ui::DevCommand::new(
            "apply",
            "Press Apply on the open plan. Runs the CLI and changes agent files.",
            true,
        ),
        ns_ui::DevCommand::new(
            "ask",
            "Open the confirmation a destructive action waits on. Nothing runs until \"confirm\".",
            true,
        )
        .arg("name", "string", true, "\"remove\" (the selection) or \"sync-all\"."),
        ns_ui::DevCommand::new(
            "confirm",
            "Press the confirm button of the open question. Runs the CLI and changes agent files.",
            true,
        ),
        ns_ui::DevCommand::new("key", "Queue one keystroke for the next frame.", true).arg(
            "key",
            "string",
            true,
            "A GPUI keystroke, such as escape, tab, or cmd-2.",
        ),
        ns_ui::DevCommand::new(
            "drag",
            "Drag the pointer inside the window, in points. Selects markdown text or drags the sidebar edge.",
            true,
        )
        .arg("x", "number", true, "Start x, in window points.")
        .arg("y", "number", true, "Start y, in window points.")
        .arg("to_x", "number", true, "End x, in window points.")
        .arg("to_y", "number", true, "End y, in window points."),
        ns_ui::DevCommand::new("tab", "Switch tab while the Install dialog is open.", true).arg(
            "name",
            "string",
            false,
            "\"skill\", \"mcp\", or \"registry\". Unknown names fall back to skill.",
        ),
        ns_ui::DevCommand::new("select", "Select a sidebar entry.", true)
            .arg(
                "index",
                "integer",
                false,
                "Index into the loaded entries. Default 0.",
            )
            .arg(
                "mode",
                "string",
                false,
                "\"replace\" (default), \"add\", or \"range\" from the anchor.",
            )
            .arg(
                "back",
                "boolean",
                false,
                "When true, show the navigation column.",
            ),
        ns_ui::DevCommand::new("menu", "Open the context menu for a sidebar row.", true).arg(
            "row",
            "integer",
            false,
            "Index into the loaded entries. Default 0.",
        ),
        ns_ui::DevCommand::new("state", "Read the window.", false),
        ns_ui::DevCommand::new("scope", "Switch scope in memory. Nothing is saved.", true).arg(
            "name",
            "string",
            false,
            "\"workspace\", or anything else for user.",
        ),
        ns_ui::DevCommand::new(
            "fail",
            "Show the toast for a rejected read-only CLI call.",
            true,
        ),
        ns_ui::DevCommand::new(
            "panel",
            "Open Activity, Settings, or close that column.",
            true,
        )
        .arg(
            "name",
            "string",
            false,
            "\"activity\", \"settings\", or anything else to close.",
        ),
        ns_ui::DevCommand::new("mcp", "Open the Install dialog on the MCP tab.", true)
            .arg(
                "transport",
                "string",
                false,
                "\"stdio\", \"http\", \"sse\", or \"json\". Default stdio.",
            )
            .arg("name", "string", false, "Fills the server name field.")
            .arg(
                "command",
                "string",
                false,
                "Fills the command field (stdio only).",
            )
            .arg("url", "string", false, "Fills the endpoint URL field.")
            .arg(
                "env",
                "string",
                false,
                "Fills the environment field; entries separated by `;`.",
            )
            .arg(
                "headers",
                "string",
                false,
                "Fills the headers field; entries separated by `;`.",
            ),
        ns_ui::DevCommand::new(
            "mcp-update",
            "Open the plan route with `synca mcp update --dry-run`. Nothing is applied.",
            true,
        )
        .arg(
            "name",
            "string",
            false,
            "The MCP key to update, or \"all\" (default) for every server with a recorded registry origin.",
        ),
        ns_ui::DevCommand::new(
            "registry",
            "Open the Install dialog on the Registry tab; this loads a list from skills.sh, which is read-only. Optionally set the view, the query, the selected result, or a repository.",
            true,
        )
        .arg(
            "view",
            "string",
            false,
            "\"search\", \"trending\", \"hot\", \"all-time\", or \"official\". Default: keep the current view.",
        )
        .arg(
            "query",
            "string",
            false,
            "Text for the search box. Two or more characters run a search.",
        )
        .arg(
            "select",
            "integer",
            false,
            "Index of the loaded result to select, which also reads its snapshot and audits.",
        )
        .arg(
            "repo",
            "string",
            false,
            "owner/repo: list the skills that repository holds (skills discover).",
        )
        .arg(
            "more",
            "boolean",
            false,
            "When true, load the next browse page.",
        ),
        ns_ui::DevCommand::new(
            "mcpreg",
            "Open the Install dialog on the MCP Registry tab; this loads a list from the Official MCP Registry, which is read-only. Optionally set the view, the query, the selected result, or load more.",
            true,
        )
        .arg(
            "view",
            "string",
            false,
            "\"search\" or \"browse\". Default: keep the current view.",
        )
        .arg(
            "query",
            "string",
            false,
            "Text for the search box. Non-empty runs a search.",
        )
        .arg(
            "select",
            "integer",
            false,
            "Index of the loaded result to select, which also reads its packages and remotes.",
        )
        .arg(
            "more",
            "boolean",
            false,
            "When true, load the next page by cursor.",
        ),
        ns_ui::DevCommand::new(
            "providers",
            "Open Settings on the providers list (synca providers list, read-only) and optionally set its filter or order.",
            true,
        )
        .arg(
            "query",
            "string",
            false,
            "Text for the providers filter box (name or id). Empty clears it.",
        )
        .arg(
            "toggle",
            "string",
            false,
            "Flip the switch of this provider id. Saved, like a click.",
        )
        .arg(
            "reload",
            "boolean",
            false,
            "When true, ask the CLI for the list again.",
        )
        .arg(
            "sort",
            "string",
            false,
            "Order for the list: name, status, or skills, each with an optional -desc suffix; \"load\" restores load order.",
        ),
        ns_ui::DevCommand::new(
            "updates",
            "Open the plan route with a dry run: \"check\" (skills update --dry-run) or \"restore\" (skills restore --dry-run); \"self\" asks whether synca itself is up to date. Nothing is applied.",
            true,
        )
        .arg(
            "name",
            "string",
            false,
            "\"check\" (default), \"restore\", or \"self\".",
        )
        .arg(
            "skill",
            "string",
            false,
            "Check one skill key instead of every remote skill.",
        ),
        ns_ui::DevCommand::new(
            "perf",
            "Time forced draws over the loaded inventory; writes synca-perf-<label>.json in the temp dir. UI state only; no CLI actions.",
            true,
        )
        .arg("label", "string", false, "Report name: letters, digits, - or _. Default run.")
        .arg("frames", "integer", false, "Frames per scenario, clamped to 1–1000. Default 60."),
        ns_ui::DevCommand::new(
            "sidebar",
            "Set the sidebar width the drag edge controls and save it. UI state only; no CLI actions.",
            true,
        )
        .arg(
            "width",
            "number",
            true,
            "Sidebar width in points, clamped to 240–560.",
        ),
        ns_ui::DevCommand::new(
            "theme",
            "Switch the light or dark appearance and save it. UI state only.",
            true,
        )
        .arg("light", "boolean", true, "True for light, false for dark."),
        ns_ui::DevCommand::new(
            "pointer",
            "Move, click or wheel inside this window, in points. The real mouse is not used.",
            true,
        )
        .arg("x", "number", true, "x, in window points.")
        .arg("y", "number", true, "y, in window points.")
        .arg("kind", "string", false, "\"move\" (default), \"click\", or \"wheel\".")
        .arg("dy", "number", false, "Wheel distance; negative goes down the page."),
    ]
}

/// A listed command with no match arm is a bug. Anything else is unknown.
#[cfg(feature = "devtools")]
fn reject_unknown(command: &str) -> String {
    if DEV_COMMANDS.contains(&command) {
        format!("command \"{command}\" is listed but has no handler")
    } else {
        ns_ui::unknown_command(command)
    }
}

#[cfg(feature = "devtools")]
impl ns_ui::DevControl for SyncaWindow {
    fn spec() -> ns_ui::DevSpec {
        ns_ui::DevSpec {
            commands: dev_commands(),
            state_schema: synca_state_schema(),
        }
    }

    fn dev(
        &mut self,
        command: &str,
        request: &serde_json::Value,
        cx: &mut gpui::Context<Self>,
    ) -> Result<serde_json::Value, String> {
        match command {
            "install" => {
                self.onboarding = Some(InstallTab::Skill);
                self.skill_source_kind =
                    match request.get("source").and_then(|value| value.as_str()) {
                        Some("remote") => SkillSourceKind::Remote,
                        Some("skills-sh") => SkillSourceKind::SkillsSh,
                        _ => SkillSourceKind::Local,
                    };
                cx.notify();
                Ok(serde_json::json!({ "dialog": "install", "tab": "skill" }))
            }
            "preview" => {
                match self.onboarding {
                    Some(InstallTab::Skill) => {
                        if let Some(source) = request.get("source").and_then(|value| value.as_str())
                        {
                            self.set_field(Field::Source, source, cx);
                        }
                        self.preview_install(cx);
                    }
                    Some(InstallTab::Mcp) => self.preview_mcp(cx),
                    // The Install button of the result on screen.
                    Some(InstallTab::Registry) => self.registry_install(cx),
                    Some(InstallTab::McpRegistry) => self.mcp_registry_install(cx),
                    None => return Err("the Install dialog is not open".into()),
                }
                Ok(serde_json::json!({ "previewed": true }))
            }
            "apply" => {
                if self.route != Route::Plan || self.plan.is_none() {
                    return Err("no plan is open".into());
                }
                // Twice, as a double click does: the second must do nothing.
                self.apply_plan(cx);
                self.apply_plan(cx);
                Ok(serde_json::json!({ "applied": true }))
            }
            "ask" => {
                match request.get("name").and_then(|value| value.as_str()) {
                    Some("remove") => {
                        let entry = self.selected.and_then(|index| self.entries.get(index));
                        let Some(kind) = entry.map(|entry| entry.kind) else {
                            return Err("nothing is selected".into());
                        };
                        self.ask_remove(self.target_keys(kind), kind, cx);
                    }
                    Some("sync-all") => self.ask_sync_all(cx),
                    _ => return Err("ask needs name=remove or name=sync-all".into()),
                }
                Ok(serde_json::json!({ "title": self.ask.as_ref().map(|ask| ask.title.clone()) }))
            }
            "confirm" => {
                if self.ask.is_none() {
                    return Err("no question is open".into());
                }
                self.confirm(cx);
                Ok(serde_json::json!({ "confirmed": true }))
            }
            "close" => {
                let closed = self.onboarding.take();
                cx.notify();
                Ok(match closed {
                    Some(tab) => serde_json::json!({ "closed": "install", "tab": tab.key() }),
                    None => serde_json::json!({ "closed": null }),
                })
            }
            "key" => {
                let key = request
                    .get("key")
                    .and_then(|value| value.as_str())
                    .ok_or("key needs key=escape, tab, cmd-2, …")?;
                gpui::Keystroke::parse(key.to_string().leak())
                    .map_err(|error| error.to_string())?;
                self.dev_key = Some(key.to_string());
                cx.notify();
                Ok(serde_json::json!({ "key": key }))
            }
            "drag" => {
                let number = |name: &str| -> Result<f32, String> {
                    request
                        .get(name)
                        .and_then(|value| value.as_f64())
                        .map(|value| value as f32)
                        .ok_or_else(|| format!("drag needs {name}"))
                };
                let drag = (number("x")?, number("y")?, number("to_x")?, number("to_y")?);
                self.dev_drag = Some(drag);
                cx.notify();
                Ok(serde_json::json!({
                    "from": [drag.0, drag.1],
                    "to": [drag.2, drag.3],
                }))
            }
            "tab" => {
                let tab = InstallTab::from_key(
                    request
                        .get("name")
                        .and_then(|value| value.as_str())
                        .unwrap_or(""),
                );
                if self.onboarding.is_none() {
                    return Err("the Install dialog is not open".into());
                }
                self.pick_install_tab(tab, cx);
                Ok(serde_json::json!({ "tab": tab.key() }))
            }
            "select" => {
                let index = request.get("index").and_then(|value| value.as_u64());
                let index = index.unwrap_or(0) as usize;
                if index >= self.entries.len() {
                    return Err(format!("no entry {index}; {} loaded", self.entries.len()));
                }
                self.route = Route::List;
                match request
                    .get("mode")
                    .and_then(|value| value.as_str())
                    .unwrap_or("replace")
                {
                    "add" => {
                        self.bulk.insert(index);
                        self.selected = Some(index);
                        self.anchor = Some(index);
                        self.reset_file();
                    }
                    "range" => {
                        if self.anchor.is_none() {
                            self.anchor = self.selected.or(Some(index));
                        }
                        self.extend_to(index, cx);
                    }
                    _ => {
                        self.bulk.clear();
                        self.bulk.insert(index);
                        self.selected = Some(index);
                        self.anchor = Some(index);
                        self.reset_file();
                    }
                }
                if request.get("back").and_then(|value| value.as_bool()) == Some(true) {
                    ns_ui::show_nav();
                } else {
                    ns_ui::show_detail();
                }
                cx.notify();
                Ok(serde_json::json!({
                    "selected": self.entries[index].key,
                    "rows": self.bulk.iter().copied().collect::<Vec<_>>(),
                }))
            }
            "menu" => {
                let index = request.get("row").and_then(|value| value.as_u64());
                let index = index.unwrap_or(0) as usize;
                if index >= self.entries.len() {
                    return Err(format!("no entry {index}; {} loaded", self.entries.len()));
                }
                if !self.bulk.contains(&index) {
                    self.click_row(index, gpui::Modifiers::default(), cx);
                }
                // The row's middle, in window points: the list's box plus the
                // scroll offset plus the row's place in the content.
                let bounds = self.list_scroll.bounds();
                let offset = self.list_scroll.offset();
                let top = self.inventory.row_top(index);
                let x = f32::from(bounds.origin.x) + 120.;
                let y = f32::from(bounds.origin.y + offset.y) + top + SIDEBAR_ROW_H / 2.;
                self.dev_pointer = Some((Pointer::RightClick, x, y));
                cx.notify();
                Ok(serde_json::json!({
                    "row": index,
                    "at": [f64::from(x), f64::from(y)],
                }))
            }
            "state" => {
                let selection = self.selected.and_then(|index| {
                    self.entries.get(index).map(|entry| SyncaSelection {
                        index,
                        key: entry.key.as_str(),
                        kind: if entry.kind == Kind::Skill {
                            "skill"
                        } else {
                            "mcp"
                        },
                        origin: Some(entry.origin.label()),
                        transport: entry
                            .server
                            .as_ref()
                            .and_then(|spec| spec.transport.as_deref()),
                        source: entry.source.as_deref(),
                        source_version: entry.source_version.as_deref(),
                    })
                });
                Ok(synca_state_value(&SyncaDevState {
                    scope: self.scope_name(),
                    selected: self.selected,
                    selection_rows: self.bulk.iter().copied().collect(),
                    entries: self.entries.len(),
                    project: self.active_project.as_deref(),
                    query: self.query.as_str(),
                    screen: synca_screen(self.panel, self.route, self.onboarding),
                    selection,
                    busy: self.busy,
                    status_bar: status_bar_text(self.busy, &self.status),
                    failures: self.failures.len(),
                    registry: registry::state_value(
                        &self.registry,
                        self.onboarding == Some(InstallTab::Registry),
                    ),
                    mcp_registry: mcp_registry::state_value(
                        &self.mcp_registry,
                        self.onboarding == Some(InstallTab::McpRegistry),
                    ),
                    providers: providers::state_value(
                        &self.providers,
                        self.panel == Panel::Settings,
                    ),
                    plan: self.plan.as_ref().map(|plan| {
                        serde_json::json!({
                            "title": plan.title,
                            "actions": plan.chips.iter().map(|(_, count)| count).sum::<usize>(),
                            "notes": plan.notes,
                        })
                    }),
                    sidebar_width: self.sidebar_width,
                    list_height: f32::from(self.list_scroll.bounds().size.height),
                }))
            }
            "scope" => {
                // In memory only: nothing is saved, so the real workspace
                // list and its active project come back with `scope name=user`.
                if request.get("name").and_then(|value| value.as_str()) == Some("workspace") {
                    self.show_place(Scope::Project, None, cx);
                } else {
                    self.show_place(Scope::User, engine::projects(self.machine.as_ref()).1, cx);
                }
                Ok(serde_json::json!({ "scope": self.scope_name() }))
            }
            "fail" => {
                // A real, read-only CLI failure: `--scope bogus` is rejected
                // before synca touches any data.
                let args = ["skills", "list", "--scope", "bogus", "--json"].map(String::from);
                let result = ns_ui::run_tool_on(self.machine.as_ref(), "synca", &args);
                let line = list_failure("skills", &result);
                self.status = "Load failed".into();
                self.fail(line.clone(), cx);
                Ok(serde_json::json!({ "toast": line }))
            }
            "panel" => {
                self.panel = match request.get("name").and_then(|value| value.as_str()) {
                    Some("activity") => Panel::Activity,
                    Some("settings") => Panel::Settings,
                    _ => Panel::Closed,
                };
                self.providers_activate(cx);
                cx.notify();
                Ok(serde_json::json!({ "panel": request.get("name") }))
            }
            "mcp" => {
                let text = |name: &str| request.get(name).and_then(|value| value.as_str());
                self.onboarding = Some(InstallTab::Mcp);
                self.mcp_transport_kind = match text("transport") {
                    Some("http") => McpTransportKind::Http,
                    Some("sse") => McpTransportKind::Sse,
                    Some("json") => McpTransportKind::Json,
                    _ => McpTransportKind::Stdio,
                };
                self.mcp_transport = match self.mcp_transport_kind {
                    McpTransportKind::Stdio => "stdio",
                    McpTransportKind::Http => "http",
                    McpTransportKind::Sse => "sse",
                    McpTransportKind::Json => "json",
                }
                .into();
                for (field, name) in [
                    (Field::Name, "name"),
                    (Field::Command, "command"),
                    (Field::Url, "url"),
                    (Field::Env, "env"),
                    (Field::Headers, "headers"),
                ] {
                    if let Some(value) = text(name) {
                        self.set_field(field, value, cx);
                    }
                }
                cx.notify();
                Ok(serde_json::json!({ "dialog": "mcp", "tab": "mcp" }))
            }
            "mcp-update" => {
                let name = request
                    .get("name")
                    .and_then(|value| value.as_str())
                    .unwrap_or("all");
                let names: Vec<String> = if name == "all" {
                    Vec::new()
                } else {
                    vec![name.to_string()]
                };
                self.plan_mcp_updates(names, cx);
                Ok(serde_json::json!({ "mcp-update": name }))
            }
            "registry" => {
                let text = |name: &str| request.get(name).and_then(|value| value.as_str());
                let view = match text("view") {
                    Some(name) => Some(match engine::RegistryView::from_key(name) {
                        Some(engine::RegistryView::Repo) | None => {
                            return Err(format!(
                                "unknown view \"{name}\"; use search, trending, hot, all-time, or official"
                            ));
                        }
                        Some(view) => view,
                    }),
                    None => None,
                };
                if let Some(repo) = text("repo") {
                    if !engine::looks_like_repo(repo) {
                        return Err(format!("\"{repo}\" is not owner/repo"));
                    }
                    self.onboarding = Some(InstallTab::Registry);
                    self.registry_open_repo(repo, cx);
                } else {
                    registry::dev_open(self, view, text("query"), cx);
                }
                if request.get("more").and_then(|value| value.as_bool()) == Some(true) {
                    if self.registry.has_more && !self.registry.loading_more {
                        self.registry_load(true, cx);
                    } else {
                        return Err("there is no further page to load".into());
                    }
                }
                if let Some(index) = request.get("select").and_then(|value| value.as_u64()) {
                    let index = index as usize;
                    if index >= self.registry.skills.len() {
                        return Err(format!(
                            "no result {index}; {} loaded (the list may still be loading)",
                            self.registry.skills.len()
                        ));
                    }
                    self.registry_select(index, cx);
                }
                cx.notify();
                Ok(serde_json::json!({
                    "dialog": "install",
                    "tab": "registry",
                    "view": self.registry.view.key(),
                }))
            }
            "mcpreg" => {
                let text = |name: &str| request.get(name).and_then(|value| value.as_str());
                let view = match text("view") {
                    Some("search") => Some(mcp_registry::McpRegistryView::Search),
                    Some("browse") => Some(mcp_registry::McpRegistryView::Browse),
                    Some(name) => {
                        return Err(format!("unknown view \"{name}\"; use search or browse"));
                    }
                    None => None,
                };
                mcp_registry::dev_open(
                    self,
                    view,
                    text("query"),
                    None,
                    request.get("more").and_then(|value| value.as_bool()) == Some(true),
                    cx,
                );
                if let Some(index) = request.get("select").and_then(|value| value.as_u64()) {
                    let index = index as usize;
                    if index >= self.mcp_registry.servers.len() {
                        return Err(format!(
                            "no result {index}; {} loaded (the list may still be loading)",
                            self.mcp_registry.servers.len()
                        ));
                    }
                    self.mcp_registry_select(index, cx);
                }
                cx.notify();
                Ok(serde_json::json!({
                    "dialog": "install",
                    "tab": "mcp-registry",
                    "view": self.mcp_registry.view.key(),
                }))
            }
            "providers" => {
                self.panel = Panel::Settings;
                if let Some(id) = request.get("toggle").and_then(|value| value.as_str()) {
                    self.toggle_provider(id, cx);
                }
                if let Some(query) = request.get("query").and_then(|value| value.as_str()) {
                    self.set_field(Field::Providers, query, cx);
                }
                if let Some(value) = request.get("sort").and_then(|value| value.as_str()) {
                    let sort = crate::providers::parse_sort(value)?;
                    self.providers.sort = sort;
                    self.providers.refilter();
                }
                if request.get("reload").and_then(|value| value.as_bool()) == Some(true) {
                    self.providers_invalidate(cx);
                } else {
                    self.providers_activate(cx);
                }
                cx.notify();
                Ok(serde_json::json!({
                    "panel": "settings",
                    "query": self.providers.query,
                    "sort": self.providers.sort.label(),
                }))
            }
            "updates" => {
                match request
                    .get("name")
                    .and_then(|value| value.as_str())
                    .unwrap_or("check")
                {
                    "restore" => self.plan_restore(cx),
                    "check" => {
                        let names: Vec<String> = request
                            .get("skill")
                            .and_then(|value| value.as_str())
                            .map(|name| vec![name.to_string()])
                            .unwrap_or_default();
                        self.plan_updates(names, cx);
                    }
                    // Settings' "Check for updates" button.
                    "self" => panes::check_for_updates(self, cx),
                    other => {
                        return Err(format!(
                            "unknown name \"{other}\"; use check, restore, or self"
                        ));
                    }
                }
                Ok(serde_json::json!({ "dry_run": true }))
            }
            "perf" => {
                let (label, frames) = perf::arguments(request)?;
                perf::start(self, label, frames, cx)
            }
            "sidebar" => {
                let width = request
                    .get("width")
                    .and_then(|value| value.as_f64())
                    .ok_or("sidebar needs width")? as f32;
                self.sidebar_width = width.clamp(engine::SIDEBAR_MIN, engine::SIDEBAR_MAX);
                // A fresh split lays the panes out at the new width.
                (self.split, self._split_sub) = Self::new_split(cx);
                self.schedule_sidebar_save(cx);
                cx.notify();
                Ok(serde_json::json!({ "sidebarWidth": self.sidebar_width }))
            }
            "theme" => {
                let light = request
                    .get("light")
                    .and_then(|value| value.as_bool())
                    .ok_or("theme needs light=true or false")?;
                self.set_light(light, cx);
                Ok(serde_json::json!({ "light": light }))
            }
            "pointer" => {
                let number = |name: &str| {
                    request
                        .get(name)
                        .and_then(|value| value.as_f64())
                        .map(|value| value as f32)
                };
                let (Some(x), Some(y)) = (number("x"), number("y")) else {
                    return Err("pointer needs x and y".into());
                };
                let kind = match request.get("kind").and_then(|value| value.as_str()) {
                    None | Some("move") => Pointer::Move,
                    Some("click") => Pointer::Click,
                    Some("wheel") => Pointer::Wheel(number("dy").unwrap_or(-120.)),
                    Some(other) => {
                        return Err(format!(
                            "unknown kind \"{other}\"; use move, click, or wheel"
                        ));
                    }
                };
                self.dev_pointer = Some((kind, x, y));
                cx.notify();
                Ok(serde_json::json!({ "at": [x, y] }))
            }
            other => Err(reject_unknown(other)),
        }
    }
}

#[cfg(all(test, feature = "devtools"))]
mod dev_contract_tests {
    use super::mcp_registry::McpRegistryState;
    use super::providers::ProvidersState;
    use super::registry::RegistryState;
    use super::{
        DEV_COMMANDS, Panel, Route, SyncaDevState, SyncaSelection, SyncaWindow, reject_unknown,
        synca_screen, synca_state_value,
    };
    use crate::InstallTab;
    use ns_ui::DevControl;

    #[test]
    fn spec_names_match_the_command_list() {
        let spec = SyncaWindow::spec();
        let names: Vec<&str> = spec
            .commands
            .iter()
            .map(|command| command.name.as_str())
            .collect();
        assert_eq!(names, DEV_COMMANDS);
    }

    #[test]
    fn an_unlisted_command_points_at_help() {
        assert_eq!(reject_unknown("nope"), ns_ui::unknown_command("nope"));
        assert!(reject_unknown("state").contains("listed"));
    }

    #[test]
    fn argument_kinds_are_protocol_kinds() {
        for command in SyncaWindow::spec().commands {
            for arg in command.args {
                assert!(
                    ns_ui::ARG_KINDS.contains(&arg.kind.as_str()),
                    "{} {}",
                    command.name,
                    arg.kind
                );
            }
        }
    }

    #[test]
    fn state_schema_requires_the_contract_keys() {
        let schema = SyncaWindow::spec().state_schema;
        assert_eq!(
            schema["$schema"],
            "https://json-schema.org/draft/2020-12/schema"
        );
        assert_eq!(schema["type"], "object");
        let required = schema["required"].as_array().expect("required");
        for key in [
            "protocol",
            "app",
            "screen",
            "selection",
            "busy",
            "mcpRegistry",
        ] {
            assert!(required.iter().any(|item| item == key), "{key}");
        }
        let selection = &schema["properties"]["selection"];
        assert!(
            selection.get("anyOf").is_some() || selection.get("properties").is_some(),
            "selection is object or null"
        );
        let registry = &schema["properties"]["mcpRegistry"]["properties"];
        for key in ["view", "status", "count", "selected", "detail"] {
            assert!(registry.get(key).is_some(), "mcpRegistry.{key}");
        }
    }

    #[test]
    fn the_providers_command_is_listed_with_its_arguments() {
        let spec = SyncaWindow::spec();
        let command = spec
            .commands
            .iter()
            .find(|command| command.name == "providers")
            .expect("providers command");
        let args: Vec<&str> = command.args.iter().map(|arg| arg.name.as_str()).collect();
        assert_eq!(args, ["query", "toggle", "reload", "sort"]);
        let properties = &spec.state_schema["properties"]["providers"]["properties"];
        for key in ["count", "managed", "present", "query", "sort"] {
            assert!(properties.get(key).is_some(), "{key}");
        }
        assert!(
            spec.state_schema["required"]
                .as_array()
                .expect("required")
                .iter()
                .any(|item| item == "providers")
        );
    }

    #[test]
    fn screen_follows_the_install_dialog_then_the_panel_then_the_route() {
        let skill = Some(InstallTab::Skill);
        assert_eq!(synca_screen(Panel::Activity, Route::List, skill), "install");
        assert_eq!(
            synca_screen(Panel::Activity, Route::List, Some(InstallTab::Mcp)),
            "install"
        );
        assert_eq!(
            synca_screen(Panel::Closed, Route::List, Some(InstallTab::Registry)),
            "registry"
        );
        assert_eq!(synca_screen(Panel::Activity, Route::List, None), "activity");
        assert_eq!(synca_screen(Panel::Settings, Route::Plan, None), "settings");
        assert_eq!(synca_screen(Panel::Closed, Route::List, None), "list");
        assert_eq!(synca_screen(Panel::Closed, Route::Plan, None), "plan");
        assert_eq!(synca_screen(Panel::Closed, Route::Update, None), "update");
    }

    #[test]
    fn a_fixture_state_keeps_old_keys_and_the_contract() {
        let stamped = ns_ui::stamp_state(
            synca_state_value(&SyncaDevState {
                scope: "user",
                selected: Some(2),
                selection_rows: vec![0, 1, 2],
                entries: 5,
                project: Some("/proj"),
                query: "demo",
                screen: "list",
                selection: Some(SyncaSelection {
                    index: 2,
                    key: "skill:demo",
                    kind: "skill",
                    origin: Some("remote"),
                    transport: None,
                    source: None,
                    source_version: None,
                }),
                busy: true,
                status_bar: "Working",
                failures: 1,
                registry: crate::registry::state_value(&RegistryState::new(), true),
                mcp_registry: crate::mcp_registry::state_value(&McpRegistryState::new(), true),
                providers: crate::providers::state_value(&ProvidersState::new(), true),
                plan: Some(
                    serde_json::json!({"title": "check updates", "actions": 1, "notes": ["update: demo"]}),
                ),
                sidebar_width: 320.,
                list_height: 400.,
            }),
            "synca",
        );
        assert_eq!(stamped["scope"], "user");
        assert_eq!(stamped["selected"], 2);
        assert_eq!(stamped["selection_rows"], serde_json::json!([0, 1, 2]));
        assert_eq!(stamped["entries"], 5);
        assert_eq!(stamped["project"], "/proj");
        assert_eq!(stamped["query"], "demo");
        assert_eq!(stamped["screen"], "list");
        assert_eq!(stamped["selection"]["index"], 2);
        assert_eq!(stamped["selection"]["key"], "skill:demo");
        assert_eq!(stamped["selection"]["kind"], "skill");
        assert_eq!(stamped["selection"]["origin"], "remote");
        for key in ["transport", "source", "source_version"] {
            assert!(stamped["selection"].get(key).is_some(), "selection.{key}");
        }
        assert_eq!(stamped["registry"]["open"], true);
        assert_eq!(stamped["registry"]["view"], "trending");
        assert_eq!(stamped["registry"]["status"], "idle");
        assert_eq!(stamped["registry"]["count"], 0);
        assert!(stamped["registry"]["selected"].is_null());
        assert_eq!(stamped["registry"]["detail"]["info"], "idle");
        assert_eq!(stamped["providers"]["open"], true);
        assert_eq!(stamped["providers"]["status"], "idle");
        assert_eq!(stamped["providers"]["count"], 0);
        assert_eq!(stamped["providers"]["managed"], 0);
        assert_eq!(stamped["providers"]["present"], 0);
        assert_eq!(stamped["providers"]["query"], "");
        assert_eq!(stamped["providers"]["sort"], "load");
        assert_eq!(stamped["plan"]["title"], "check updates");
        assert_eq!(stamped["sidebarWidth"], 320.);
        assert_eq!(stamped["busy"], true);
        assert_eq!(stamped["protocol"], 1);
        assert_eq!(stamped["app"], "synca");

        let empty = ns_ui::stamp_state(
            synca_state_value(&SyncaDevState {
                scope: "workspace",
                selected: None,
                selection_rows: Vec::new(),
                entries: 0,
                project: None,
                query: "",
                screen: "activity",
                selection: None,
                busy: false,
                status_bar: "0 skills · 0 mcp",
                failures: 0,
                registry: crate::registry::state_value(&RegistryState::new(), false),
                mcp_registry: crate::mcp_registry::state_value(&McpRegistryState::new(), false),
                providers: crate::providers::state_value(&ProvidersState::new(), false),
                plan: None,
                sidebar_width: 320.,
                list_height: 400.,
            }),
            "synca",
        );
        assert!(empty["selected"].is_null());
        assert!(
            empty["selection_rows"]
                .as_array()
                .is_some_and(Vec::is_empty)
        );
        assert!(empty["project"].is_null());
        assert!(empty["selection"].is_null());
        assert!(empty["plan"].is_null());
        assert_eq!(empty["registry"]["open"], false);
        assert_eq!(empty["providers"]["open"], false);
        assert_eq!(empty["screen"], "activity");
        assert_eq!(empty["busy"], false);
    }
}

#[cfg(test)]
mod command_row_tests {
    use super::*;
    use std::cell::Cell;

    struct Footer(Rc<Cell<usize>>);

    impl Render for Footer {
        fn render(&mut self, _: &mut Window, _: &mut Context<Self>) -> impl IntoElement {
            let runs = self.0.clone();
            div().size_full().child(view::command(
                "reload",
                gpui_kit::assets::IconName::RefreshCw,
                "Reload",
                "Reload the inventory",
                false,
                move |_, _, _| runs.set(runs.get() + 1),
            ))
        }
    }

    #[gpui::test]
    fn enter_and_space_run_a_focused_command_once(cx: &mut gpui::TestAppContext) {
        let runs = Rc::new(Cell::new(0));
        let counted = runs.clone();
        cx.update(gpui_kit::init);
        let (_, cx) = cx.add_window_view(move |_, _| Footer(counted));
        cx.update(|window, cx| window.focus_next(cx));
        cx.run_until_parked();
        for (presses, key) in ["enter", "space"].into_iter().enumerate() {
            let keystroke = gpui::Keystroke::parse(key).unwrap();
            cx.simulate_event(gpui::KeyDownEvent {
                keystroke: keystroke.clone(),
                is_held: false,
                prefer_character_input: false,
            });
            cx.simulate_event(gpui::KeyUpEvent { keystroke });
            assert_eq!(runs.get(), presses + 1, "{key}");
        }
    }
}

#[cfg(test)]
mod status_tests {
    use super::*;

    #[test]
    fn the_status_bar_returns_to_the_summary_when_a_command_ends() {
        assert_eq!(status_bar_text(true, "4 skills · 2 mcp"), "Working");
        assert_eq!(
            status_bar_text(false, "4 skills · 2 mcp"),
            "4 skills · 2 mcp"
        );
    }

    fn row(key: &str, ok: bool, error: &str) -> engine::McpProbeRow {
        engine::McpProbeRow {
            key: key.into(),
            ok,
            skipped: false,
            error: error.into(),
            tools: 0,
            resources: 0,
            prompts: 0,
            tokens: 0,
        }
    }

    #[test]
    fn a_probe_failure_returns_only_when_it_changes_or_is_asked_for() {
        let mut shown = ProbeFailures::new();
        let broken = [row("web", false, "refused")];
        let mut probe =
            |rows: &[engine::McpProbeRow], asked| probe_news(&mut shown, "user ", rows, asked);
        assert_eq!(probe(&broken, false), ProbeNews::Failure);
        assert_eq!(probe(&broken, false), ProbeNews::Known);
        assert_eq!(probe(&broken, true), ProbeNews::Failure);
        assert_eq!(
            probe(&[row("web", false, "timeout")], false),
            ProbeNews::Failure
        );
        assert_eq!(probe(&broken, false), ProbeNews::Failure);
        assert_eq!(probe(&[row("web", true, "")], false), ProbeNews::Result);
        assert_eq!(probe(&broken, false), ProbeNews::Failure);
    }
}

#[cfg(test)]
mod view_tests {
    use super::*;

    #[test]
    fn sidebar_focus_follows_the_open_detail() {
        assert!(sidebar_paints_entry_focus(Route::List, false, false, false));
        assert!(sidebar_paints_entry_focus(Route::List, false, true, true));
        assert!(!sidebar_paints_entry_focus(Route::List, false, true, false));
        assert!(!sidebar_paints_entry_focus(Route::List, true, false, false));
        assert!(sidebar_paints_entry_focus(Route::Plan, false, false, true));
        assert!(!sidebar_paints_entry_focus(Route::Plan, true, false, true));
        assert!(!sidebar_paints_entry_focus(
            Route::Update,
            false,
            false,
            false
        ));
    }

    #[test]
    fn the_main_page_is_the_panel_and_a_plan_stays_off_it() {
        assert_eq!(main_page(Panel::Closed, Route::List), MainPage::Detail);
        assert_eq!(main_page(Panel::Closed, Route::Plan), MainPage::Detail);
        assert_eq!(main_page(Panel::Closed, Route::Update), MainPage::Update);
        assert_eq!(main_page(Panel::Activity, Route::List), MainPage::Activity);
        assert_eq!(main_page(Panel::Activity, Route::Plan), MainPage::Activity);
        assert_eq!(main_page(Panel::Settings, Route::Plan), MainPage::Settings);
        assert_eq!(
            main_page(Panel::Settings, Route::Update),
            MainPage::Settings
        );
    }

    fn item(name: &str, path: &str, dir: bool, depth: u32) -> TreeItem {
        TreeItem {
            name: name.into(),
            path: path.into(),
            dir,
            depth,
        }
    }

    #[test]
    fn tree_nests_files_under_their_folder() {
        let items = vec![
            item("references", "/s/references", true, 0),
            item("a.md", "/s/references/a.md", false, 1),
            item("SKILL.md", "/s/SKILL.md", false, 0),
        ];
        let nodes = tree_nodes(&items, &[]);
        assert_eq!(nodes.len(), 2, "one folder and one file at the top");
    }

    fn menu_entry(kind: Kind, key: &str, origin: engine::Origin, source: Option<&str>) -> Entry {
        Entry {
            kind,
            key: key.into(),
            title: key.into(),
            description: String::new(),
            paths: Vec::new(),
            links: Vec::new(),
            synced: None,
            tokens: None,
            probed_at: None,
            probe_error: None,
            mismatch: false,
            origin,
            source: source.map(str::to_string),
            source_type: None,
            source_version: None,
            server: None,
        }
    }

    #[test]
    fn update_keys_keep_remote_skills_and_sourced_mcps() {
        let entries = vec![
            menu_entry(
                Kind::Skill,
                "remote-skill",
                engine::Origin::Remote,
                Some("owner/repo"),
            ),
            menu_entry(Kind::Skill, "local-skill", engine::Origin::Local, None),
            menu_entry(
                Kind::Mcp,
                "sourced-mcp",
                engine::Origin::Remote,
                Some("registry/server"),
            ),
            menu_entry(Kind::Mcp, "plain-mcp", engine::Origin::Remote, None),
        ];
        let keys: Vec<String> = ["remote-skill", "local-skill", "sourced-mcp", "plain-mcp"]
            .iter()
            .map(|key| key.to_string())
            .collect();
        assert_eq!(
            updatable_keys(&entries, &keys, Kind::Skill),
            ["remote-skill"]
        );
        assert_eq!(updatable_keys(&entries, &keys, Kind::Mcp), ["sourced-mcp"]);
    }

    #[test]
    fn open_folders_include_the_ones_above_the_open_file() {
        let items = vec![
            item("references", "/s/references", true, 0),
            item("deep", "/s/references/deep", true, 1),
            item("a.md", "/s/references/deep/a.md", false, 2),
        ];
        let open = open_folders("/s", "/s/references/deep/a.md", &items);
        assert!(open.contains(&"/s/references".to_string()));
        assert!(open.contains(&"/s/references/deep".to_string()));
    }

    #[test]
    fn wheel_stays_until_the_end_then_lets_the_parent_move() {
        assert!(wheel_stays(-30., 100., -20.), "room toward the end");
        assert!(!wheel_stays(-120., 100., -20.), "already at the end");
        assert!(wheel_stays(-20., 100., 20.), "room toward the start");
        assert!(!wheel_stays(20., 100., 20.), "already at the start");
        assert!(!wheel_stays(-20., 0., -20.), "a section that cannot scroll");
        assert!(!wheel_stays(0., 100., 0.), "no wheel delta");
    }

    #[gpui::test]
    fn closed_folder_hides_its_children(cx: &mut gpui::TestAppContext) {
        cx.update(gpui_kit::init);
        let items = vec![
            item("references", "/s/references", true, 0),
            item("a.md", "/s/references/a.md", false, 1),
            item("SKILL.md", "/s/SKILL.md", false, 0),
        ];
        let shown = |open: &[String]| {
            let nodes = tree_nodes(&items, open);
            let state = cx.update(|cx| cx.new(|cx| TreeState::new(cx).items(nodes)));
            cx.update(|cx| {
                let state = state.read(cx);
                (0..)
                    .map_while(|at| state.entry(at))
                    .map(|entry| entry.item().id.to_string())
                    .collect::<Vec<_>>()
            })
        };
        assert_eq!(shown(&[]), vec!["/s/references", "/s/SKILL.md"]);
        assert_eq!(
            shown(&["/s/references".to_string()]),
            vec!["/s/references", "/s/references/a.md", "/s/SKILL.md"]
        );
    }

    #[test]
    fn skill_list_accepts_null_description_and_skips_bad_rows() {
        let json = r#"[
            {"key":"a","display_name":"a","description":null,"presence":[],"mismatch":false},
            {"key":"b","description":"ok","presence":[{"agent":"agents","path":"/p","content_hash":"h","symlink_target":null}]},
            {"key":"c","presence":"not a list"}
        ]"#;
        let (rows, skipped) = parse_rows::<SkillRow>("skill", json).unwrap();
        let keys: Vec<&str> = rows.iter().map(|row| row.key.as_str()).collect();
        assert_eq!(keys, vec!["a", "b"]);
        assert_eq!(rows[0].description, "");
        assert_eq!(rows[1].description, "ok");
        assert_eq!(skipped.len(), 1);
        assert!(skipped[0].starts_with("Skipped skill c:"), "{skipped:?}");
        assert!(parse_rows::<SkillRow>("skill", "not json").is_err());
    }

    #[test]
    fn skill_origin_defaults_to_local_when_the_cli_omits_it() {
        let json = include_str!("../fixtures/skills-list-origin.json");
        let (rows, skipped) = parse_rows::<SkillRow>("skill", json).unwrap();
        assert!(skipped.is_empty(), "{skipped:?}");
        assert_eq!(rows.len(), 3);
        let origin = |row: &SkillRow| engine::Origin::from_field(row.origin.as_deref());
        assert_eq!(origin(&rows[0]), engine::Origin::Remote);
        assert_eq!(rows[0].source.as_deref(), Some("vercel-labs/skills"));
        assert_eq!(rows[0].source_type.as_deref(), Some("github"));
        assert_eq!(origin(&rows[1]), engine::Origin::Local);
        assert!(rows[1].source.is_none() && rows[1].source_type.is_none());
        assert_eq!(rows[2].key, "old-binary-row");
        assert_eq!(origin(&rows[2]), engine::Origin::Local, "no origin field");
    }

    #[test]
    fn the_list_drops_columns_before_the_name() {
        let all = ListColumns {
            origin: true,
            tokens: true,
        };
        // The default list and the smallest one-pane window keep every column.
        assert_eq!(list_columns(engine::SIDEBAR_DEFAULT), all);
        assert_eq!(list_columns(ns_ui::MIN_WINDOW.0 - 40.), all);
        assert_eq!(
            list_columns(engine::SIDEBAR_MIN),
            ListColumns {
                origin: false,
                tokens: false
            }
        );
        // Narrower never brings a column back.
        let mut last = list_columns(engine::SIDEBAR_MAX);
        for width in (engine::SIDEBAR_MIN as u32..engine::SIDEBAR_MAX as u32).rev() {
            let now = list_columns(width as f32);
            assert!(now.origin <= last.origin && now.tokens <= last.tokens);
            last = now;
        }
        const { assert!(COL_ORIGIN_W >= 40., "fits the word remote") };
    }

    #[test]
    fn the_result_names_the_credentials_not_carried_over() {
        let applied = r#"{"notes":["add mcp 'a' to hub + agents","credentials not carried over for a: env TOKEN."],"actions":[]}"#;
        assert_eq!(
            engine::applied_message("Add a", applied),
            "Applied: Add a\ncredentials not carried over for a: env TOKEN."
        );
        assert_eq!(
            engine::applied_message("Add a", r#"{"notes":[]}"#),
            "Applied: Add a"
        );
    }

    #[test]
    fn plan_notes_and_origin_actions_reach_the_plan_view() {
        let text = include_str!("../fixtures/update-plan.json");
        let (chips, conflicts) = engine::parse_plan(text);
        assert!(conflicts.is_empty());
        assert!(chips.iter().any(|(kind, _)| kind == "record_origin"));
        assert_eq!(engine::plan_notes(text).len(), 3);
        let clone = Apply::Update(vec!["a".into()]);
        match PlanView::clone_apply(&clone) {
            Apply::Update(names) => assert_eq!(names, ["a"]),
            _ => panic!("update plan must clone as an update"),
        }
    }

    #[test]
    fn skill_json_reads_source() {
        assert_eq!(
            SyncaWindow::json_skill_source(r#"{"source":"owner/repo"}"#).unwrap(),
            "owner/repo"
        );
    }

    #[test]
    fn mcp_json_accepts_server_object() {
        let value: serde_json::Value = serde_json::from_str(
            r#"{"name":"demo","transport":"http","url":"https://example.com/mcp"}"#,
        )
        .unwrap();
        assert_eq!(value["transport"], "http");
    }

    #[test]
    fn mcp_import_decides_transport_from_shape() {
        let plain =
            parse_json_mcp(r#"{"name":"a","type":"remote","url":"https://example.dev/mcp"}"#)
                .unwrap();
        assert_eq!(plain.transport, "http");
        assert_eq!(plain.url.as_deref(), Some("https://example.dev/mcp"));
        assert!(plain.command.is_none());

        let sse = parse_json_mcp(r#"{"name":"a","url":"https://example.dev/sse"}"#).unwrap();
        assert_eq!(sse.transport, "sse");

        let server_url =
            parse_json_mcp(r#"{"mcpServers":{"a":{"serverUrl":"https://example.dev/mcp"}}}"#)
                .unwrap();
        assert_eq!(server_url.name, "a");
        assert_eq!(server_url.transport, "http");
        assert_eq!(server_url.url.as_deref(), Some("https://example.dev/mcp"));

        let stdio = parse_json_mcp(
            r#"{"name":"a","command":["node","my server.js"],"args":["--x","y z"]}"#,
        )
        .unwrap();
        assert_eq!(stdio.transport, "stdio");
        assert_eq!(
            stdio.command.as_deref(),
            Some("node 'my server.js' --x 'y z'")
        );
    }

    #[test]
    fn mcp_import_reads_env_headers_and_enabled() {
        let parsed = parse_json_mcp(
            r#"{"name":"a","command":"npx","transport":"stdio",
                "env":{"API_KEY":"s3cret","LOG_LEVEL":"debug"},
                "headers":{"Authorization":"Bearer t"},
                "environment":{"IGNORED":"yes"},"enabled":false}"#,
        )
        .unwrap();
        assert_eq!(parsed.env, "API_KEY=s3cret\nLOG_LEVEL=debug");
        assert_eq!(parsed.headers, "Authorization=Bearer t");
        assert_eq!(parsed.enabled, Some(false));
    }

    #[test]
    fn mcp_origin_follows_the_transport() {
        let row = |normalized: serde_json::Value| McpRow {
            key: "demo".into(),
            presence: vec![McpPresence {
                agent: engine::CANONICAL_AGENT.into(),
                path: String::new(),
                fingerprint: String::new(),
                normalized: Some(normalized),
            }],
            mismatch: false,
            source: None,
            source_type: None,
            source_version: None,
            tokens: None,
            probed_at: None,
            probe_ok: None,
            probe_error: None,
        };
        for transport in ["http", "sse", "HTTP"] {
            assert_eq!(
                mcp_origin(&row(serde_json::json!({"transport": transport}))),
                engine::Origin::Remote,
                "{transport} is remote"
            );
        }
        assert_eq!(
            mcp_origin(&row(
                serde_json::json!({"transport":"stdio","command":["npx"]})
            )),
            engine::Origin::Local
        );
        let mut no_config = row(serde_json::json!({"transport":"http"}));
        no_config.presence[0].normalized = None;
        assert_eq!(mcp_origin(&no_config), engine::Origin::Local);
        let fallback = McpRow {
            key: "demo".into(),
            presence: vec![
                McpPresence {
                    agent: "cursor".into(),
                    path: String::new(),
                    fingerprint: String::new(),
                    normalized: Some(serde_json::json!({"transport":"stdio"})),
                },
                McpPresence {
                    agent: engine::CANONICAL_AGENT.into(),
                    path: String::new(),
                    fingerprint: String::new(),
                    normalized: Some(serde_json::json!({"transport":"sse"})),
                },
            ],
            mismatch: false,
            source: None,
            source_type: None,
            source_version: None,
            tokens: None,
            probed_at: None,
            probe_ok: None,
            probe_error: None,
        };
        assert_eq!(
            mcp_origin(&fallback),
            engine::Origin::Remote,
            "the hub's transport wins over an earlier presence"
        );
    }

    #[test]
    fn key_lines_parse_pairs_and_report_bad_lines() {
        let pairs = parse_key_lines(
            "Environment",
            "# comment\n\nAPI_KEY = s3cret\nLOG_LEVEL=debug\n",
        )
        .unwrap();
        assert_eq!(
            pairs,
            vec![
                ("API_KEY".to_string(), "s3cret".to_string()),
                ("LOG_LEVEL".to_string(), "debug".to_string())
            ]
        );
        assert_eq!(
            parse_key_lines("Headers", "Authorization\n").unwrap_err(),
            "Headers line 1: expected KEY=VALUE"
        );
        assert_eq!(
            parse_key_lines("Headers", "=token\n").unwrap_err(),
            "Headers line 1: the name before '=' is empty"
        );
    }

    /// The Go CLI splits the line again. The same file is checked there
    /// against `ParseCommandLine`.
    #[test]
    fn shell_quote_keeps_a_command_line_round_trip_safe() {
        #[derive(serde::Deserialize)]
        struct Case {
            argv: Vec<String>,
            line: String,
        }
        let cases: Vec<Case> = serde_json::from_str(include_str!(
            "../../../go/internal/core/testdata/window_command_lines.json"
        ))
        .unwrap();
        assert!(!cases.is_empty());
        for case in cases {
            let quoted: Vec<String> = case.argv.iter().map(|part| shell_quote(part)).collect();
            assert_eq!(quoted.join(" "), case.line);
        }
    }

    #[test]
    fn an_imported_server_keeps_numbers_and_booleans() {
        let import = parse_json_mcp(
            r#"{"mcpServers":{"db":{"command":"db-server","args":["--port",5432,true],
                "env":{"PORT":8080,"DEBUG":false}}}}"#,
        )
        .unwrap();
        assert_eq!(
            import.command.as_deref(),
            Some("db-server --port 5432 true")
        );
        let mut env: Vec<&str> = import.env.lines().collect();
        env.sort_unstable();
        assert_eq!(env, ["DEBUG=false", "PORT=8080"]);
    }
    #[test]
    fn frontmatter_becomes_metadata_rows_and_body() {
        let (rows, body) =
            split_frontmatter("---\nname: demo\ndescription: first\n  second\n---\n# Body\n");
        assert_eq!(
            rows,
            vec![
                ("name".to_string(), "demo".to_string()),
                ("description".to_string(), "first second".to_string())
            ]
        );
        assert_eq!(body, "# Body\n");
    }

    #[test]
    fn metadata_parser_preserves_value_pipes() {
        let (rows, body) = markdown_with_metadata("---\nname: a | b\n---\nbody");
        assert_eq!(
            rows.unwrap(),
            vec![("name".to_string(), "a | b".to_string())]
        );
        assert_eq!(body, "body");
    }

    #[test]
    fn a_selected_row_follows_its_entry_when_the_list_changes() {
        let list = |keys: &[(Kind, &str)]| {
            keys.iter()
                .map(|(kind, key)| menu_entry(*kind, key, engine::Origin::Local, None))
                .collect::<Vec<_>>()
        };
        let before = list(&[(Kind::Skill, "b"), (Kind::Skill, "c"), (Kind::Mcp, "b")]);
        let after = list(&[(Kind::Skill, "a"), (Kind::Skill, "b"), (Kind::Mcp, "b")]);
        assert_eq!(moved_row(&before, &after, 0), Some(1));
        assert_eq!(moved_row(&before, &after, 1), None);
        assert_eq!(moved_row(&before, &after, 2), Some(2));
    }

    #[test]
    fn install_tabs_round_trip_and_unknown_falls_back_to_skill() {
        for tab in [InstallTab::Skill, InstallTab::Mcp, InstallTab::Registry] {
            assert_eq!(InstallTab::from_key(tab.key()), tab);
        }
        assert_eq!(InstallTab::from_key("nonsense"), InstallTab::Skill);
    }

    #[test]
    fn each_install_tab_has_its_own_detail() {
        assert_ne!(InstallTab::Skill.detail(), InstallTab::Mcp.detail());
        assert_ne!(InstallTab::Registry.detail(), InstallTab::Mcp.detail());
        assert_ne!(InstallTab::Registry.detail(), InstallTab::Skill.detail());
    }

    #[test]
    fn detail_layout_changes_with_the_pane() {
        let narrow = detail_layout(360.);
        assert_eq!(narrow.card_cols, 1);
        assert!(narrow.files_stacked);
        assert!(!narrow.agents_beside);

        let medium = detail_layout(600.);
        assert_eq!(medium.card_cols, 2);
        assert!(medium.files_stacked);

        let split = detail_layout(700.);
        assert_eq!(split.card_cols, 2);
        assert!(!split.files_stacked);
        assert!(split.tree_w > 0.);

        let wide = detail_layout(900.);
        assert_eq!(wide.card_cols, 4);
        assert!(!wide.agents_beside);

        let beside = detail_layout(1100.);
        assert!(beside.agents_beside);
        assert!(beside.tree_w > wide.tree_w);
    }

    #[test]
    fn mcp_token_estimate_uses_the_hub_or_any_agent() {
        let other = serde_json::json!({"command": "x"});
        let hub = serde_json::json!({"command": "hub-server-with-a-longer-body"});
        let row = McpRow {
            key: "demo".into(),
            presence: vec![
                McpPresence {
                    agent: "grok".into(),
                    path: String::new(),
                    fingerprint: String::new(),
                    normalized: Some(other),
                },
                McpPresence {
                    agent: engine::CANONICAL_AGENT.into(),
                    path: String::new(),
                    fingerprint: String::new(),
                    normalized: Some(hub.clone()),
                },
            ],
            mismatch: false,
            source: None,
            source_type: None,
            source_version: None,
            tokens: None,
            probed_at: None,
            probe_ok: None,
            probe_error: None,
        };
        assert_eq!(mcp_row_tokens(&row), (mcp_tokens(Some(&hub)), None, None));
        let only_agent = McpRow {
            key: "demo".into(),
            presence: vec![McpPresence {
                agent: "grok".into(),
                path: String::new(),
                fingerprint: String::new(),
                normalized: Some(serde_json::json!({"command": "x"})),
            }],
            mismatch: false,
            source: None,
            source_type: None,
            source_version: None,
            tokens: None,
            probed_at: None,
            probe_ok: None,
            probe_error: None,
        };
        assert!(mcp_row_tokens(&only_agent).0.is_some());
    }

    #[test]
    fn mcp_row_tokens_prefers_the_probe_cache() {
        let row = |tokens: Option<u64>, probe_ok: Option<bool>, error: Option<&str>| {
            let mut item = mcp_row_tokens_row();
            item.tokens = tokens;
            item.probed_at = Some("2026-10-29T15:15:59.538Z".into());
            item.probe_ok = probe_ok;
            item.probe_error = error.map(str::to_string);
            item
        };
        let estimate = mcp_row_tokens(&row(None, None, None)).0.unwrap();

        let probed = row(Some(1304), Some(true), None);
        let (tokens, probed_at, probe_error) = mcp_row_tokens(&probed);
        assert_eq!(tokens, Some(1304));
        assert!(probed_at.is_some());
        assert_eq!(probe_error, None);

        let failed = row(None, Some(false), Some("connection refused"));
        let (tokens, probed_at, probe_error) = mcp_row_tokens(&failed);
        assert_eq!(tokens, Some(estimate));
        assert!(probed_at.is_some());
        assert_eq!(probe_error.as_deref(), Some("connection refused"));

        // A failed probe's cached tokens are stale; the estimate wins.
        let stale = row(Some(999), Some(false), None);
        let (tokens, _, probe_error) = mcp_row_tokens(&stale);
        assert_eq!(tokens, Some(estimate));
        assert_eq!(probe_error, None);
    }

    fn mcp_row_tokens_row() -> McpRow {
        McpRow {
            key: "demo".into(),
            presence: vec![McpPresence {
                agent: engine::CANONICAL_AGENT.into(),
                path: String::new(),
                fingerprint: String::new(),
                normalized: Some(serde_json::json!({"command": "x"})),
            }],
            mismatch: false,
            source: None,
            source_type: None,
            source_version: None,
            tokens: None,
            probed_at: None,
            probe_ok: None,
            probe_error: None,
        }
    }

    #[test]
    fn tokens_tip_explains_each_state() {
        let entry = |probed_at: Option<&str>, probe_error: Option<&str>| Entry {
            kind: Kind::Mcp,
            key: "demo".into(),
            title: "Demo".into(),
            description: String::new(),
            paths: Vec::new(),
            links: Vec::new(),
            synced: None,
            tokens: Some(1304),
            probed_at: probed_at.map(str::to_string),
            probe_error: probe_error.map(str::to_string),
            mismatch: false,
            origin: engine::Origin::Remote,
            source: None,
            source_type: None,
            source_version: None,
            server: None,
        };
        let unprobed = tokens_tip(&entry(None, None));
        assert!(unprobed.contains("config JSON bytes / 4"));
        assert!(unprobed.contains("Probe tokens"));

        let measured = tokens_tip(&entry(Some("2026-10-29T15:15:59.538Z"), None));
        assert!(measured.contains("Measured from the server"));
        assert!(measured.contains("Probed "));

        let failed = tokens_tip(&entry(Some("2026-10-29T15:15:59.538Z"), Some("refused")));
        assert!(failed.contains("Probe failed (refused)"));
        assert!(failed.contains("estimate"));

        let skill = Entry {
            kind: Kind::Skill,
            ..entry(None, None)
        };
        assert!(tokens_tip(&skill).contains("SKILL.md bytes / 4"));
    }

    #[test]
    fn auto_probe_picks_unprobed_enabled_mcps_with_a_config() {
        let entry =
            |kind: Kind, probed: bool, tokens: Option<usize>, enabled: Option<bool>| Entry {
                kind,
                key: "demo".into(),
                title: "Demo".into(),
                description: String::new(),
                paths: Vec::new(),
                links: Vec::new(),
                synced: None,
                tokens,
                probed_at: probed.then(|| "2026-10-29T15:15:59.538Z".to_string()),
                probe_error: None,
                mismatch: false,
                origin: engine::Origin::Local,
                source: None,
                source_type: None,
                source_version: None,
                server: Some(ServerSpec {
                    enabled,
                    ..ServerSpec::default()
                }),
            };
        let entries = vec![
            entry(Kind::Mcp, false, Some(100), None),
            entry(Kind::Mcp, true, Some(100), None),
            entry(Kind::Mcp, false, Some(100), Some(false)),
            entry(Kind::Mcp, false, None, None),
            entry(Kind::Skill, false, Some(100), None),
        ];
        // The probed row, the disabled server and the config-less row stay out.
        assert_eq!(auto_probe_keys(&entries), ["demo"]);
    }

    #[test]
    fn preview_truncates_on_a_char_boundary() {
        let dir = std::env::temp_dir().join(format!("synca-preview-utf8-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        std::fs::create_dir_all(&dir).unwrap();
        let path = dir.join("SKILL.md");
        // Byte 8000 falls inside a 2-byte char, the same panic the window hit
        // on skill files longer than the preview cap.
        let mut body = "a".repeat(7999);
        body.push('ó');
        body.push_str(&"b".repeat(100));
        std::fs::write(&path, &body).unwrap();

        let preview = read_preview(path.to_str().unwrap());
        assert!(preview.ends_with("\n…"));
        let shown = preview.trim_end_matches("\n…");
        assert!(shown.is_char_boundary(shown.len()));
        assert!(shown.len() <= 8000);
        assert_eq!(&body[..shown.len()], shown);

        let _ = std::fs::remove_dir_all(&dir);
    }
}
