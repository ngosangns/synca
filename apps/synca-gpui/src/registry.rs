//! The Registry tab of the Install dialog: skills.sh search and browse, a
//! detail area with the SKILL.md preview and audits, and the actions that hand
//! over to the existing plan route. Every call runs the `synca` CLI on a
//! background task. A sequence number per request keeps a slow answer from
//! overwriting a newer one.

use std::time::Duration;

use gpui::{
    AppContext as _, Context, IntoElement, ParentElement as _, ScrollHandle, ScrollStrategy,
    Styled as _, UniformListScrollHandle, div, px,
};
use gpui_kit::assets::IconName;
use gpui_kit::component::alert::Alert;
use gpui_kit::component::button::ButtonVariant;
use gpui_kit::component::input::Input;
use gpui_kit::component::list::ListItem;
use gpui_kit::component::{ActiveTheme as _, Sizable as _, StyledExt as _, h_flex, v_flex};
use ns_ui::{Machine, Tone};

use crate::browser;
use crate::detail;
use crate::engine::{
    self, AuditRow, AuditStatus, RegistryInfo, RegistryRow, RegistrySkill, RegistryView,
};
use crate::view::{tipped, working};
use crate::{After, Apply, SyncaWindow};
#[cfg(feature = "devtools")]
use crate::{Field, InstallTab};

/// Quiet period after a keystroke before a search goes to the network.
const REGISTRY_DEBOUNCE_MS: u64 = 300;
/// Height of the file preview, and the longest preview kept.
const PREVIEW_H: f32 = 260.;
const PREVIEW_LIMIT: usize = 64 * 1024;
const FILES_SHOWN: usize = 24;

/// A request that has not answered, answered, or failed.
pub(crate) enum Load<T> {
    Idle,
    Loading,
    Ready(T),
    Failed(String),
}

impl<T> Load<T> {
    #[cfg(feature = "devtools")]
    pub(crate) fn label(&self) -> &'static str {
        match self {
            Load::Idle => "idle",
            Load::Loading => "loading",
            Load::Ready(_) => "ready",
            Load::Failed(_) => "error",
        }
    }
}

pub(crate) struct RegistryState {
    pub(crate) view: RegistryView,
    pub(crate) query: String,
    /// The repository the Repo view lists.
    pub(crate) repo: String,
    /// Bumped for every list request; an answer for an older number is dropped.
    pub(crate) list_seq: u64,
    pub(crate) status: Load<()>,
    pub(crate) skills: Vec<RegistrySkill>,
    pub(crate) rows: Vec<RegistryRow>,
    pub(crate) total: usize,
    pub(crate) page: usize,
    pub(crate) has_more: bool,
    pub(crate) loading_more: bool,
    pub(crate) summary: String,
    pub(crate) selected: Option<usize>,
    /// Bumped for every selection; info and audit answers carry it.
    pub(crate) detail_seq: u64,
    pub(crate) info: Load<RegistryInfo>,
    pub(crate) audit: Load<Vec<AuditRow>>,
    pub(crate) open_file: Option<String>,
    pub(crate) prompt_busy: bool,
    /// Bumped for every query change so only the latest debounce fires.
    pub(crate) query_job: u64,
    pub(crate) list_scroll: UniformListScrollHandle,
    pub(crate) file_scroll: ScrollHandle,
}

impl RegistryState {
    pub(crate) fn new() -> Self {
        Self {
            view: RegistryView::Trending,
            query: String::new(),
            repo: String::new(),
            list_seq: 0,
            status: Load::Idle,
            skills: Vec::new(),
            rows: Vec::new(),
            total: 0,
            page: 0,
            has_more: false,
            loading_more: false,
            summary: String::new(),
            selected: None,
            detail_seq: 0,
            info: Load::Idle,
            audit: Load::Idle,
            open_file: None,
            prompt_busy: false,
            query_job: 0,
            list_scroll: UniformListScrollHandle::new(),
            file_scroll: ScrollHandle::new(),
        }
    }

    pub(crate) fn selected_skill(&self) -> Option<&RegistrySkill> {
        self.selected.and_then(|index| self.skills.get(index))
    }

    fn clear_list(&mut self) {
        self.skills.clear();
        self.rows.clear();
        self.total = 0;
        self.page = 0;
        self.has_more = false;
        self.loading_more = false;
        self.summary.clear();
        self.clear_detail();
        self.list_scroll.scroll_to_item(0, ScrollStrategy::Top);
    }

    fn clear_detail(&mut self) {
        self.selected = None;
        self.detail_seq = self.detail_seq.wrapping_add(1);
        self.info = Load::Idle;
        self.audit = Load::Idle;
        self.open_file = None;
        self.prompt_busy = false;
    }

    fn search_ready(&self) -> bool {
        self.query
            .trim()
            .trim_start_matches('-')
            .trim()
            .chars()
            .count()
            >= engine::SEARCH_MIN_CHARS
    }
}

/// What the list call returns once parsed.
enum Fetched {
    Page(engine::RegistryPage),
    Official(engine::OfficialList),
}

/// Runs the CLI and parses a successful answer. A failed exit keeps the
/// message and hint the CLI printed.
pub(crate) fn run_parsed<T>(
    machine: Option<&Machine>,
    args: Vec<String>,
    parse: fn(&str) -> Result<T, String>,
) -> Result<T, String> {
    let result = ns_ui::run_tool_on(machine, "synca", &args);
    let text = result.text();
    if result.ok {
        parse(&text)
    } else {
        Err(engine::failure_message(&text))
    }
}

impl SyncaWindow {
    /// The Registry tab came to the front: load the first list once.
    pub(crate) fn registry_activate(&mut self, cx: &mut Context<Self>) {
        if matches!(self.registry.status, Load::Idle)
            && (self.registry.view != RegistryView::Search || self.registry.search_ready())
        {
            self.registry_load(false, cx);
        }
        cx.notify();
    }

    pub(crate) fn registry_set_view(&mut self, view: RegistryView, cx: &mut Context<Self>) {
        if self.registry.view == view && matches!(self.registry.status, Load::Ready(_)) {
            return;
        }
        self.registry.view = view;
        self.registry.query_job = self.registry.query_job.wrapping_add(1);
        self.registry.list_seq = self.registry.list_seq.wrapping_add(1);
        self.registry.status = Load::Idle;
        self.registry.clear_list();
        if view != RegistryView::Search || self.registry.search_ready() {
            self.registry_load(false, cx);
        }
        cx.notify();
    }

    /// The search text changed. Typing switches to the Search view and loads
    /// after a quiet period; a query that is too short clears the results.
    pub(crate) fn registry_query_changed(&mut self, cx: &mut Context<Self>) {
        self.registry.query_job = self.registry.query_job.wrapping_add(1);
        let job = self.registry.query_job;
        if !self.registry.search_ready() {
            if self.registry.view == RegistryView::Search {
                self.registry.list_seq = self.registry.list_seq.wrapping_add(1);
                self.registry.status = Load::Idle;
                self.registry.clear_list();
            }
            cx.notify();
            return;
        }
        if self.registry.view == RegistryView::Repo && engine::looks_like_repo(&self.registry.query)
        {
            cx.notify();
            return;
        }
        cx.spawn(async move |this, cx| {
            cx.background_executor()
                .timer(Duration::from_millis(REGISTRY_DEBOUNCE_MS))
                .await;
            this.update(cx, |this, cx| {
                if this.registry.query_job == job {
                    this.registry_search_now(cx);
                }
            })
            .ok();
        })
        .detach();
        cx.notify();
    }

    /// Lists the skills one repository holds.
    pub(crate) fn registry_open_repo(&mut self, source: &str, cx: &mut Context<Self>) {
        self.registry.query_job = self.registry.query_job.wrapping_add(1);
        self.registry.repo = source.trim().to_string();
        self.registry.view = RegistryView::Repo;
        self.registry.status = Load::Idle;
        self.registry.clear_list();
        self.registry_load(false, cx);
    }

    /// Enter in the search box, or the end of the debounce.
    pub(crate) fn registry_search_now(&mut self, cx: &mut Context<Self>) {
        self.registry.query_job = self.registry.query_job.wrapping_add(1);
        if !self.registry.search_ready() {
            return;
        }
        self.registry.view = RegistryView::Search;
        self.registry.clear_list();
        self.registry_load(false, cx);
    }

    /// Asks the CLI for the current view. `append` loads the next browse page.
    pub(crate) fn registry_load(&mut self, append: bool, cx: &mut Context<Self>) {
        let view = self.registry.view;
        let page = if append { self.registry.page + 1 } else { 0 };
        let repo = self.registry.repo.clone();
        let args = match view {
            RegistryView::Search => {
                engine::registry_search_args(&self.registry.query, engine::SEARCH_LIMIT)
            }
            RegistryView::Official => Ok(engine::registry_official_args()),
            RegistryView::Repo => engine::registry_discover_args(&self.registry.repo),
            _ => engine::registry_browse_args(view, page),
        };
        let args = match args {
            Ok(args) => args,
            Err(message) => {
                self.registry.status = Load::Failed(message);
                cx.notify();
                return;
            }
        };
        self.registry.list_seq = self.registry.list_seq.wrapping_add(1);
        let seq = self.registry.list_seq;
        if append {
            self.registry.loading_more = true;
        } else {
            self.registry.status = Load::Loading;
        }
        cx.notify();
        let machine = self.machine.clone();
        cx.spawn(async move |this, cx| {
            let fetched = cx
                .background_spawn(async move {
                    if view == RegistryView::Official {
                        run_parsed(machine.as_ref(), args, engine::parse_official)
                            .map(Fetched::Official)
                    } else if view == RegistryView::Repo {
                        run_parsed(machine.as_ref(), args, engine::parse_discover)
                            .map(|found| Fetched::Page(engine::discovered_page(&repo, found)))
                    } else if view == RegistryView::Search {
                        run_parsed(machine.as_ref(), args, engine::parse_search).map(Fetched::Page)
                    } else {
                        run_parsed(machine.as_ref(), args, engine::parse_browse).map(Fetched::Page)
                    }
                })
                .await;
            this.update(cx, |this, cx| {
                if this.registry.list_seq != seq {
                    return;
                }
                this.registry_apply(fetched, append);
                cx.notify();
            })
            .ok();
        })
        .detach();
    }

    fn registry_apply(&mut self, fetched: Result<Fetched, String>, append: bool) {
        let reg = &mut self.registry;
        reg.loading_more = false;
        match fetched {
            Err(message) => {
                if append {
                    reg.has_more = false;
                }
                reg.status = Load::Failed(message);
            }
            Ok(Fetched::Page(page)) => {
                let offset = if append { reg.skills.len() } else { 0 };
                if !append {
                    reg.skills.clear();
                    reg.rows.clear();
                }
                reg.rows
                    .extend((offset..offset + page.skills.len()).map(RegistryRow::Skill));
                reg.skills.extend(page.skills);
                reg.total = page.total.max(reg.skills.len());
                reg.page = page.page;
                reg.has_more = page.has_more;
                reg.summary = if reg.view == RegistryView::Repo {
                    format!("{} skills in {}", reg.skills.len(), reg.repo)
                } else if reg.view == RegistryView::Search {
                    match reg.skills.len() {
                        1 => "1 result".to_string(),
                        count => format!("{count} results"),
                    }
                } else {
                    format!("{} of {}", reg.skills.len(), reg.total)
                };
                reg.status = Load::Ready(());
            }
            Ok(Fetched::Official(list)) => {
                let (skills, rows) = engine::official_rows(&list);
                reg.summary = format!(
                    "{} owners · {} skills",
                    list.total_owners, list.total_skills
                );
                reg.total = skills.len();
                reg.skills = skills;
                reg.rows = rows;
                reg.page = 0;
                reg.has_more = false;
                reg.status = Load::Ready(());
            }
        }
    }

    /// Selects a result and asks for its snapshot and audits.
    pub(crate) fn registry_select(&mut self, index: usize, cx: &mut Context<Self>) {
        let Some(skill) = self.registry.skills.get(index) else {
            return;
        };
        let id = skill.id.clone();
        self.registry.selected = Some(index);
        self.registry.detail_seq = self.registry.detail_seq.wrapping_add(1);
        let seq = self.registry.detail_seq;
        self.registry.open_file = None;
        self.registry.prompt_busy = false;
        self.registry.file_scroll = ScrollHandle::new();
        match engine::registry_info_args(&id, true) {
            Ok(args) => {
                self.registry.info = Load::Loading;
                let machine = self.machine.clone();
                cx.spawn(async move |this, cx| {
                    let info = cx
                        .background_spawn(async move {
                            run_parsed(machine.as_ref(), args, engine::parse_info)
                        })
                        .await;
                    this.update(cx, |this, cx| {
                        if this.registry.detail_seq != seq {
                            return;
                        }
                        this.registry.info = match info {
                            Ok(info) => Load::Ready(info),
                            Err(message) => Load::Failed(message),
                        };
                        cx.notify();
                    })
                    .ok();
                })
                .detach();
            }
            Err(message) => self.registry.info = Load::Failed(message),
        }
        match engine::registry_audit_args(&id) {
            Ok(args) => {
                self.registry.audit = Load::Loading;
                let machine = self.machine.clone();
                cx.spawn(async move |this, cx| {
                    let audits = cx
                        .background_spawn(async move {
                            run_parsed(machine.as_ref(), args, engine::parse_audit)
                        })
                        .await;
                    this.update(cx, |this, cx| {
                        if this.registry.detail_seq != seq {
                            return;
                        }
                        this.registry.audit = match audits {
                            Ok(rows) => Load::Ready(rows),
                            Err(message) => Load::Failed(message),
                        };
                        cx.notify();
                    })
                    .ok();
                })
                .detach();
            }
            Err(message) => self.registry.audit = Load::Failed(message),
        }
        cx.notify();
    }

    /// `skills use`, then the prompt goes to the clipboard.
    pub(crate) fn registry_copy_prompt(&mut self, cx: &mut Context<Self>) {
        if self.registry.prompt_busy {
            return;
        }
        let Some(skill) = self.registry.selected_skill() else {
            return;
        };
        let args = match engine::registry_use_args(&skill.source, &skill.slug) {
            Ok(args) => args,
            Err(message) => {
                self.fail(message.clone(), cx);
                return;
            }
        };
        self.registry.prompt_busy = true;
        let seq = self.registry.detail_seq;
        cx.notify();
        let machine = self.machine.clone();
        cx.spawn(async move |this, cx| {
            let prompt = cx
                .background_spawn(
                    async move { run_parsed(machine.as_ref(), args, engine::parse_use) },
                )
                .await;
            this.update(cx, |this, cx| {
                if this.registry.detail_seq == seq {
                    this.registry.prompt_busy = false;
                }
                match prompt {
                    Ok(prompt) => {
                        cx.write_to_clipboard(gpui::ClipboardItem::new_string(prompt.prompt));
                        this.note("Prompt copied. Paste it into an agent.", cx);
                    }
                    Err(message) => {
                        this.fail(message, cx);
                    }
                }
                cx.notify();
            })
            .ok();
        })
        .detach();
    }

    /// Dry-run first: the plan route shows it and holds the Apply button.
    pub(crate) fn registry_install(&mut self, cx: &mut Context<Self>) {
        let Some(skill) = self.registry.selected_skill() else {
            return;
        };
        let source = match engine::registry_install_source(skill) {
            Ok(source) => source,
            Err(message) => {
                self.fail(message.clone(), cx);
                return;
            }
        };
        match engine::registry_install_args(self.scope, self.dir(), &source, true) {
            Ok(args) => {
                self.onboarding = None;
                self.run(
                    engine::with_agents(args, &self.disabled),
                    "dry-run",
                    cx,
                    After::Plan(format!("install skill · {source}"), Apply::Registry(source)),
                );
            }
            Err(message) => self.fail(message.clone(), cx),
        }
    }

    /// Opens the skills.sh page. Only an https link is handed to the system.
    pub(crate) fn registry_open_page(&mut self, cx: &mut Context<Self>) {
        let Some(url) = self
            .registry
            .selected_skill()
            .map(|skill| skill.url.clone())
        else {
            return;
        };
        if url.starts_with("https://") {
            ns_ui::open_url(&url);
        } else {
            self.fail("The registry gave a link that is not https.", cx);
        }
    }
}

/// The JSON the `state` dev command reports under `registry`.
#[cfg(feature = "devtools")]
pub(crate) fn state_value(reg: &RegistryState, open: bool) -> serde_json::Value {
    let error = match &reg.status {
        Load::Failed(message) => Some(message.as_str()),
        _ => None,
    };
    let audits = match &reg.audit {
        Load::Ready(rows) => rows.len(),
        _ => 0,
    };
    let files = match &reg.info {
        Load::Ready(info) => info.files.len(),
        _ => 0,
    };
    serde_json::json!({
        "open": open,
        "view": reg.view.key(),
        "query": reg.query,
        "repo": reg.repo,
        "status": reg.status.label(),
        "error": error,
        "count": reg.skills.len(),
        "total": reg.total,
        "page": reg.page,
        "has_more": reg.has_more,
        "loading_more": reg.loading_more,
        "summary": reg.summary,
        "selected": reg.selected_skill().map(|skill| skill.id.as_str()),
        "detail": {
            "info": reg.info.label(),
            "audit": reg.audit.label(),
            "audits": audits,
            "files": files,
            "open_file": reg.open_file,
        },
        "seq": reg.list_seq,
    })
}

/// Search box, view buttons, results and the picked skill of the Registry tab.
pub(crate) fn body(
    window: &mut SyncaWindow,
    frame: &mut gpui::Window,
    cx: &mut Context<SyncaWindow>,
) -> gpui::Div {
    const VIEWS: [(&str, &str); 5] = [
        ("Search", "Search skills.sh by name"),
        ("Trending", "Most installed in the last day"),
        ("Hot", "Rising fastest on skills.sh right now"),
        ("All time", "Most installed of all time"),
        (
            "Official",
            "Skills from their owners' official accounts (needs an API token)",
        ),
    ];
    let current = window.registry.view;
    let buttons = RegistryView::ALL
        .into_iter()
        .zip(VIEWS)
        .map(|(view, (label, hint))| {
            (
                format!("registry-view-{}", view.key()),
                label,
                hint,
                view == current,
            )
        })
        .collect();
    let mut body = v_flex()
        .gap_2()
        .child(Input::new(&window.registry_input))
        .child(browser::views(buttons, cx, |this, index, cx| {
            this.registry_set_view(RegistryView::ALL[index], cx)
        }))
        .children(repo_button(&window.registry, cx))
        .child(list_section(&window.registry, cx));
    if let Some(detail) = detail_section(window, frame, cx) {
        body = body.child(detail);
    }
    body
}

/// A typed `owner/repo` can list that repository's skills.
fn repo_button(reg: &RegistryState, cx: &mut Context<SyncaWindow>) -> Option<gpui::Div> {
    let source = reg.query.trim().to_string();
    if !engine::looks_like_repo(&source) {
        return None;
    }
    let hint = format!("List the skills in {source}");
    Some(h_flex().child(tipped(
        "registry-repo",
        Some(IconName::Folder),
        format!("Skills in {source}"),
        hint,
        ButtonVariant::Secondary,
        false,
        cx.listener(move |this, _, _, cx| this.registry_open_repo(&source, cx)),
    )))
}

fn list_section(reg: &RegistryState, cx: &mut Context<SyncaWindow>) -> gpui::AnyElement {
    match &reg.status {
        Load::Loading => browser::loading("Searching skills.sh…"),
        Load::Idle if reg.view == RegistryView::Repo => browser::nothing(
            IconName::Search,
            "Pick a repository",
            "Type owner/repo in the search box.",
        ),
        Load::Idle if reg.view == RegistryView::Search => browser::nothing(
            IconName::Search,
            "Search skills.sh",
            "Type at least 2 characters, or pick Trending, Hot, or All time.",
        ),
        Load::Idle => browser::loading("Loading…"),
        Load::Failed(message) => browser::failure(
            "registry-retry",
            message,
            "Ask skills.sh again",
            cx.listener(|this, _, _, cx| {
                this.registry.list_seq = this.registry.list_seq.wrapping_add(1);
                this.registry.status = Load::Idle;
                this.registry_activate(cx);
            }),
            cx,
        ),
        Load::Ready(()) if reg.rows.is_empty() => browser::nothing(
            IconName::Inbox,
            "No skills found",
            "Try another word or a different list.",
        ),
        Load::Ready(()) => browser::results(
            "registry-list",
            &reg.summary,
            reg.rows.len(),
            reg.has_more
                .then_some((reg.loading_more, "Load the next 200 skills")),
            &reg.list_scroll,
            cx,
            result_row,
            |this, cx| this.registry_load(true, cx),
        ),
    }
}

fn result_row(
    window: &mut SyncaWindow,
    row: usize,
    cx: &mut Context<SyncaWindow>,
) -> gpui::AnyElement {
    let reg = &window.registry;
    match reg.rows.get(row) {
        Some(RegistryRow::Owner {
            name,
            installs,
            skills,
        }) => {
            let installs = engine::format_installs(*installs);
            browser::row(
                ("registry-owner", row),
                false,
                name.clone(),
                format!("{skills} skills · {installs}"),
                format!("{name}: {skills} official skills, {installs} installs"),
                Vec::new(),
                |_, _, _| {},
                cx,
            )
            .into_any_element()
        }
        Some(&RegistryRow::Skill(at)) => {
            let skill = &reg.skills[at];
            let place = if skill.source_type == "github" {
                skill.source.clone()
            } else {
                format!("{} · {}", skill.source, skill.source_type)
            };
            let installs = engine::format_installs(skill.installs);
            let hint = format!(
                "{} · {installs} installs. Click to see the preview, audits and actions.",
                skill.id
            );
            let mut suffix = Vec::new();
            if skill.official {
                suffix.push(
                    ns_ui::soft_tag(ns_ui::Tone::Accent, cx)
                        .small()
                        .child("official")
                        .into_any_element(),
                );
            }
            suffix.push(
                div()
                    .text_xs()
                    .text_color(cx.theme().muted_foreground)
                    .child(installs)
                    .into_any_element(),
            );
            browser::row(
                ("registry-row", row),
                reg.selected == Some(at),
                skill.name.clone(),
                place,
                hint,
                suffix,
                cx.listener(move |this, _, _, cx| this.registry_select(at, cx)),
                cx,
            )
            .into_any_element()
        }
        None => div().into_any_element(),
    }
}

fn audit_tone(status: AuditStatus) -> Tone {
    match status {
        AuditStatus::Pass => Tone::Ok,
        AuditStatus::Warn => Tone::Warn,
        AuditStatus::Fail => Tone::Err,
        AuditStatus::Unknown => Tone::Neutral,
    }
}

fn audit_alert(id: usize, status: AuditStatus, text: String) -> Alert {
    let id = ("registry-audit", id);
    match audit_tone(status) {
        Tone::Ok => Alert::success(id, text),
        Tone::Warn => Alert::warning(id, text),
        Tone::Err => Alert::error(id, text),
        Tone::Accent | Tone::Neutral => Alert::info(id, text),
    }
}

/// Cuts a preview on a char boundary so a huge snapshot never stalls a frame.
pub(crate) fn clip_preview(text: &str) -> String {
    if text.len() <= PREVIEW_LIMIT {
        return text.to_string();
    }
    let mut end = PREVIEW_LIMIT;
    while !text.is_char_boundary(end) {
        end -= 1;
    }
    format!("{}\n…", &text[..end])
}

fn detail_section(
    window: &mut SyncaWindow,
    frame: &mut gpui::Window,
    cx: &mut Context<SyncaWindow>,
) -> Option<gpui::AnyElement> {
    let viewport = f32::from(frame.viewport_size().width);
    let muted = cx.theme().muted_foreground;
    let width = ((viewport - 32.).min(640.) - 48.).max(240.);
    let scope_project = window.scope == engine::Scope::Project;
    let reg = &mut window.registry;
    let skill = reg.selected_skill()?.clone();
    let install = engine::registry_install_source(&skill);
    let installable = install.is_ok();
    let well_known = skill.source_type == "well-known";
    let mut meta = vec![skill.source.clone(), skill.source_type.clone()];
    let installs = match &reg.info {
        Load::Ready(info) => info.installs.unwrap_or(skill.installs),
        _ => skill.installs,
    };
    meta.push(format!("{} installs", engine::format_installs(installs)));
    if let Some(change) = skill.change {
        meta.push(format!("{change:+} today"));
    }
    if skill.duplicate {
        meta.push("duplicate listing".into());
    }
    let install_tip = match &install {
        Ok(_) if scope_project => {
            "Preview the install in this workspace, then apply it from the plan".to_string()
        }
        Ok(_) => "Preview the install for the user scope, then apply it from the plan".to_string(),
        Err(message) => message.clone(),
    };
    let prompt_tip = if well_known {
        "A prompt is not available for well-known sites yet".to_string()
    } else {
        "Copy a prompt with this SKILL.md to paste into an agent".to_string()
    };
    let mut panel = v_flex()
        .w_full()
        .gap_2()
        .pt_2()
        .border_t_1()
        .border_color(cx.theme().border)
        .child(
            h_flex()
                .gap_2()
                .flex_wrap()
                .child(div().text_lg().font_semibold().child(skill.name.clone()))
                .children(skill.official.then(|| {
                    ns_ui::soft_tag(ns_ui::Tone::Accent, cx)
                        .small()
                        .child("official")
                })),
        )
        .child(div().text_xs().text_color(muted).child(meta.join(" · ")))
        .child(
            h_flex()
                .flex_wrap()
                .gap_2()
                .child(tipped(
                    "registry-install",
                    Some(IconName::Download),
                    "Install…",
                    install_tip,
                    ButtonVariant::Primary,
                    !installable,
                    cx.listener(|this, _, _, cx| this.registry_install(cx)),
                ))
                .child(tipped(
                    "registry-prompt",
                    Some(IconName::Copy),
                    if reg.prompt_busy {
                        "Copying…"
                    } else {
                        "Copy prompt"
                    },
                    prompt_tip,
                    ButtonVariant::Secondary,
                    well_known || reg.prompt_busy,
                    cx.listener(|this, _, _, cx| this.registry_copy_prompt(cx)),
                ))
                .child(tipped(
                    "registry-repo-skills",
                    Some(IconName::Folder),
                    "More from this repo",
                    format!("List every skill in {}", skill.source),
                    ButtonVariant::Secondary,
                    well_known,
                    {
                        let source = skill.source.clone();
                        cx.listener(move |this, _, _, cx| this.registry_open_repo(&source, cx))
                    },
                ))
                .child(tipped(
                    "registry-open",
                    Some(IconName::Globe),
                    "Open on skills.sh",
                    skill.url.clone(),
                    ButtonVariant::Secondary,
                    false,
                    cx.listener(|this, _, _, cx| this.registry_open_page(cx)),
                )),
        );

    panel = panel.child(div().text_sm().font_semibold().child("Audits"));
    panel = panel.child(match &reg.audit {
        Load::Idle | Load::Loading => working("Reading audits…").into_any_element(),
        Load::Failed(message) => {
            Alert::warning("registry-audit-failed", message.clone()).into_any_element()
        }
        Load::Ready(rows) if rows.is_empty() => {
            Alert::info("registry-audit-none", "No audits for this skill yet.").into_any_element()
        }
        Load::Ready(rows) => {
            let mut list = v_flex().gap_2();
            for (index, row) in rows.iter().enumerate() {
                let mut notes = Vec::new();
                if let Some(risk) = &row.risk_level {
                    notes.push(format!("Risk {risk}"));
                }
                if !row.categories.is_empty() {
                    notes.push(row.categories.join(", "));
                }
                if let Some(day) = row.audited_at.get(..10) {
                    notes.push(format!("Audited {day}"));
                }
                let text = format!("{}: {}. {}", row.provider, row.status.label(), row.summary)
                    .trim_end_matches(". ")
                    .to_string();
                list = list.child(
                    v_flex()
                        .gap_1()
                        .child(audit_alert(index, row.status, text))
                        .children((!notes.is_empty()).then(|| {
                            div()
                                .pl_4()
                                .text_xs()
                                .text_color(muted)
                                .child(notes.join(" · "))
                        })),
                );
            }
            list.into_any_element()
        }
    });

    panel = panel.child(div().text_sm().font_semibold().child("Files"));
    match &reg.info {
        Load::Idle | Load::Loading => {
            panel = panel.child(working("Reading the snapshot…"));
        }
        Load::Failed(message) => {
            panel = panel.child(Alert::info(
                "registry-no-preview",
                format!("No preview: {message}"),
            ));
        }
        Load::Ready(info) if info.files.is_empty() => {
            panel = panel.child(Alert::info(
                "registry-no-files",
                "The registry has no files for this skill.",
            ));
        }
        Load::Ready(info) => {
            let open = reg
                .open_file
                .clone()
                .or_else(|| info.skill_md().map(|file| file.path.clone()))
                .or_else(|| info.files.first().map(|file| file.path.clone()))
                .unwrap_or_default();
            let mut files = v_flex();
            for (index, file) in info.files.iter().take(FILES_SHOWN).enumerate() {
                let path = file.path.clone();
                let size = format!("{} B", file.size);
                files = files.child(
                    ListItem::new(("registry-file", index))
                        .selected(path == open)
                        .on_click(cx.listener(move |this, _, _, cx| {
                            this.registry.open_file = Some(path.clone());
                            this.registry.file_scroll = ScrollHandle::new();
                            cx.notify();
                        }))
                        .child(
                            h_flex()
                                .gap_2()
                                .text_xs()
                                .child(div().flex_1().min_w_0().truncate().child(file.path.clone()))
                                .child(div().flex_none().text_color(muted).child(size)),
                        ),
                );
            }
            if info.files.len() > FILES_SHOWN {
                files = files.child(
                    div()
                        .px_2()
                        .text_xs()
                        .text_color(muted)
                        .child(format!("and {} more files", info.files.len() - FILES_SHOWN)),
                );
            }
            panel = panel.child(files);
            let content = info
                .files
                .iter()
                .find(|file| file.path == open)
                .and_then(|file| file.contents.as_deref());
            match content {
                Some(text) => {
                    let clipped = clip_preview(text);
                    panel = panel.child(v_flex().h(px(PREVIEW_H)).child(detail::nested_scroll(
                        "registry-preview",
                        &reg.file_scroll,
                        detail::file_body(&open, &clipped, width),
                    )));
                }
                None => {
                    panel = panel.child(Alert::info(
                        "registry-no-contents",
                        "This file has no preview in the registry.",
                    ));
                }
            }
        }
    }
    Some(panel.into_any_element())
}

/// Dev commands set the search box without waiting for a keystroke.
#[cfg(feature = "devtools")]
pub(crate) fn dev_open(
    window: &mut SyncaWindow,
    view: Option<RegistryView>,
    query: Option<&str>,
    cx: &mut Context<SyncaWindow>,
) {
    window.onboarding = Some(InstallTab::Registry);
    if let Some(query) = query {
        window.set_field(Field::Registry, query, cx);
    }
    match (view, query) {
        (Some(view), _) => {
            window.registry.status = Load::Idle;
            window.registry_set_view(view, cx);
        }
        (None, Some(query)) if query.trim().chars().count() >= engine::SEARCH_MIN_CHARS => {
            window.registry_search_now(cx);
        }
        _ => window.registry_activate(cx),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn preview_cuts_on_a_char_boundary() {
        let mut text = "a".repeat(PREVIEW_LIMIT - 1);
        text.push('ó');
        text.push_str("tail");
        let clipped = clip_preview(&text);
        assert!(clipped.ends_with("\n…"));
        assert!(clipped.len() <= PREVIEW_LIMIT + 4);
        assert_eq!(clip_preview("short"), "short");
    }

    #[test]
    fn audit_status_maps_to_theme_severity() {
        assert!(audit_tone(AuditStatus::Pass) == Tone::Ok);
        assert!(audit_tone(AuditStatus::Warn) == Tone::Warn);
        assert!(audit_tone(AuditStatus::Fail) == Tone::Err);
        assert!(audit_tone(AuditStatus::Unknown) == Tone::Neutral);
    }

    #[test]
    fn a_short_query_is_not_searchable() {
        let mut state = RegistryState::new();
        state.query = " - ".into();
        assert!(!state.search_ready());
        state.query = "a".into();
        assert!(!state.search_ready());
        state.query = " re ".into();
        assert!(state.search_ready());
    }

    #[test]
    fn an_older_answer_is_recognised_by_its_sequence() {
        let mut state = RegistryState::new();
        let first = state.list_seq.wrapping_add(1);
        state.list_seq = first;
        let second = state.list_seq.wrapping_add(1);
        state.list_seq = second;
        assert_ne!(state.list_seq, first);
        assert_eq!(state.list_seq, second);
        state.selected = Some(0);
        let before = state.detail_seq;
        state.clear_detail();
        assert_ne!(state.detail_seq, before);
        assert!(state.selected.is_none());
    }
}
