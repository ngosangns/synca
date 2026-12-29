//! The MCP Registry tab of the Install dialog: search and browse the Official
//! MCP Registry, a detail area with the server's packages and remotes, and an
//! Install that prefills the MCP form and previews the plan. Every call runs
//! the `synca` CLI on a background task. A sequence number per request keeps a
//! slow answer from overwriting a newer one.

use std::time::Duration;

use gpui::{
    AppContext as _, Context, IntoElement, ParentElement as _, ScrollStrategy, Styled as _,
    UniformListScrollHandle, div, prelude::FluentBuilder as _,
};
use gpui_kit::assets::IconName;
use gpui_kit::component::alert::Alert;
use gpui_kit::component::button::ButtonVariant;
use gpui_kit::component::input::Input;
use gpui_kit::component::tag::Tag;
use gpui_kit::component::{ActiveTheme as _, Sizable as _, StyledExt as _, h_flex, v_flex};

use crate::browser;
use crate::engine;
use crate::registry::{Load, run_parsed};
use crate::view::{tipped, working};
use crate::{Field, SyncaWindow};

/// Quiet period after a keystroke before a search goes to the network.
const MCP_DEBOUNCE_MS: u64 = 300;
/// Page size asked from the registry.
const MCP_LIMIT: usize = 50;

/// The two MCP Registry lists.
#[derive(Clone, Copy, PartialEq, Eq, Debug)]
pub(crate) enum McpRegistryView {
    Search,
    Browse,
}

impl McpRegistryView {
    pub(crate) fn key(self) -> &'static str {
        match self {
            Self::Search => "search",
            Self::Browse => "browse",
        }
    }
}

pub(crate) struct McpRegistryState {
    pub(crate) view: McpRegistryView,
    pub(crate) query: String,
    /// Bumped for every list request; an answer for an older number is dropped.
    pub(crate) list_seq: u64,
    pub(crate) status: Load<()>,
    pub(crate) servers: Vec<engine::McpRegistryServer>,
    pub(crate) next_cursor: Option<String>,
    pub(crate) loading_more: bool,
    pub(crate) summary: String,
    pub(crate) selected: Option<usize>,
    /// Bumped for every selection; the info answer carries it.
    pub(crate) detail_seq: u64,
    pub(crate) info: Load<engine::McpRegistryInfo>,
    /// Bumped for every query change so only the latest debounce fires.
    pub(crate) query_job: u64,
    pub(crate) list_scroll: UniformListScrollHandle,
}

impl McpRegistryState {
    pub(crate) fn new() -> Self {
        Self {
            view: McpRegistryView::Browse,
            query: String::new(),
            list_seq: 0,
            status: Load::Idle,
            servers: Vec::new(),
            next_cursor: None,
            loading_more: false,
            summary: String::new(),
            selected: None,
            detail_seq: 0,
            info: Load::Idle,
            query_job: 0,
            list_scroll: UniformListScrollHandle::new(),
        }
    }

    fn selected_server(&self) -> Option<&engine::McpRegistryServer> {
        self.selected.and_then(|index| self.servers.get(index))
    }

    fn clear_list(&mut self) {
        self.servers.clear();
        self.next_cursor = None;
        self.loading_more = false;
        self.summary.clear();
        self.clear_detail();
        self.list_scroll.scroll_to_item(0, ScrollStrategy::Top);
    }

    fn clear_detail(&mut self) {
        self.selected = None;
        self.detail_seq = self.detail_seq.wrapping_add(1);
        self.info = Load::Idle;
    }
}

impl SyncaWindow {
    /// The MCP Registry tab came to the front: load the first list once.
    pub(crate) fn mcp_registry_activate(&mut self, cx: &mut Context<Self>) {
        if matches!(self.mcp_registry.status, Load::Idle) {
            self.mcp_registry_load(false, cx);
        }
        cx.notify();
    }

    pub(crate) fn mcp_registry_set_view(&mut self, view: McpRegistryView, cx: &mut Context<Self>) {
        if self.mcp_registry.view == view && matches!(self.mcp_registry.status, Load::Ready(())) {
            return;
        }
        self.mcp_registry.view = view;
        self.mcp_registry.query_job = self.mcp_registry.query_job.wrapping_add(1);
        self.mcp_registry.list_seq = self.mcp_registry.list_seq.wrapping_add(1);
        self.mcp_registry.status = Load::Idle;
        self.mcp_registry.clear_list();
        if view == McpRegistryView::Browse || !self.mcp_registry.query.trim().is_empty() {
            self.mcp_registry_load(false, cx);
        }
        cx.notify();
    }

    /// The search text changed; a quiet period follows so typing does not
    /// hammer the registry.
    pub(crate) fn mcp_registry_query_changed(&mut self, cx: &mut Context<Self>) {
        self.mcp_registry.query_job = self.mcp_registry.query_job.wrapping_add(1);
        let job = self.mcp_registry.query_job;
        if self.mcp_registry.query.trim().is_empty() {
            cx.notify();
            return;
        }
        cx.spawn(async move |this, cx| {
            cx.background_executor()
                .timer(Duration::from_millis(MCP_DEBOUNCE_MS))
                .await;
            this.update(cx, |this, cx| {
                if this.mcp_registry.query_job == job {
                    this.mcp_registry_search_now(cx);
                }
            })
            .ok();
        })
        .detach();
        cx.notify();
    }

    /// Enter in the search box, or the end of the debounce.
    pub(crate) fn mcp_registry_search_now(&mut self, cx: &mut Context<Self>) {
        self.mcp_registry.query_job = self.mcp_registry.query_job.wrapping_add(1);
        if self.mcp_registry.query.trim().is_empty() {
            return;
        }
        self.mcp_registry.view = McpRegistryView::Search;
        self.mcp_registry.clear_list();
        self.mcp_registry_load(false, cx);
    }

    /// Asks the CLI for the current view. `append` loads the next page by cursor.
    pub(crate) fn mcp_registry_load(&mut self, append: bool, cx: &mut Context<Self>) {
        let view = self.mcp_registry.view;
        let query = self.mcp_registry.query.trim().to_string();
        let args = match view {
            McpRegistryView::Search => engine::mcp_registry_search_args(&query, MCP_LIMIT),
            McpRegistryView::Browse => Ok(engine::mcp_registry_browse_args(MCP_LIMIT)),
        };
        let mut args = match args {
            Ok(args) => args,
            Err(message) => {
                self.mcp_registry.status = Load::Failed(message);
                cx.notify();
                return;
            }
        };
        if append && let Some(cursor) = self.mcp_registry.next_cursor.clone() {
            args.push("--cursor".into());
            args.push(cursor);
        }
        self.mcp_registry.list_seq = self.mcp_registry.list_seq.wrapping_add(1);
        let seq = self.mcp_registry.list_seq;
        if append {
            self.mcp_registry.loading_more = true;
        } else {
            self.mcp_registry.status = Load::Loading;
        }
        cx.notify();
        let machine = self.machine.clone();
        cx.spawn(async move |this, cx| {
            let page = cx
                .background_spawn(async move {
                    run_parsed(machine.as_ref(), args, engine::parse_mcp_registry_list)
                })
                .await;
            this.update(cx, |this, cx| {
                if this.mcp_registry.list_seq != seq {
                    return;
                }
                this.mcp_registry_apply(page, append);
                cx.notify();
            })
            .ok();
        })
        .detach();
    }

    fn mcp_registry_apply(
        &mut self,
        fetched: Result<engine::McpRegistryPage, String>,
        append: bool,
    ) {
        let reg = &mut self.mcp_registry;
        reg.loading_more = false;
        match fetched {
            Err(message) => {
                if append {
                    reg.has_more_stop();
                }
                reg.status = Load::Failed(message);
            }
            Ok(page) => {
                if !append {
                    reg.servers.clear();
                }
                let count = page.servers.len();
                reg.servers.extend(page.servers);
                reg.next_cursor = page.next_cursor;
                reg.summary = match reg.view {
                    McpRegistryView::Search => match reg.servers.len() {
                        1 => "1 result".to_string(),
                        count => format!("{count} results"),
                    },
                    McpRegistryView::Browse => format!("{} newest servers", reg.servers.len()),
                };
                reg.status = Load::Ready(());
                let _ = count;
            }
        }
    }

    /// Selects a result and asks for its packages and remotes.
    pub(crate) fn mcp_registry_select(&mut self, index: usize, cx: &mut Context<Self>) {
        let Some(server) = self.mcp_registry.servers.get(index) else {
            return;
        };
        let name = server.name.clone();
        self.mcp_registry.selected = Some(index);
        self.mcp_registry.detail_seq = self.mcp_registry.detail_seq.wrapping_add(1);
        let seq = self.mcp_registry.detail_seq;
        match engine::mcp_registry_info_args(&name) {
            Ok(args) => {
                self.mcp_registry.info = Load::Loading;
                let machine = self.machine.clone();
                cx.spawn(async move |this, cx| {
                    let info = cx
                        .background_spawn(async move {
                            run_parsed(machine.as_ref(), args, engine::parse_mcp_registry_info)
                        })
                        .await;
                    this.update(cx, |this, cx| {
                        if this.mcp_registry.detail_seq != seq {
                            return;
                        }
                        this.mcp_registry.info = match info {
                            Ok(info) => Load::Ready(info),
                            Err(message) => Load::Failed(message),
                        };
                        cx.notify();
                    })
                    .ok();
                })
                .detach();
            }
            Err(message) => self.mcp_registry.info = Load::Failed(message),
        }
        cx.notify();
    }

    /// Prefills the MCP form from the selected server, then previews the plan.
    /// Values the registry marks secret are left empty for the user to fill.
    pub(crate) fn mcp_registry_install(&mut self, cx: &mut Context<Self>) {
        let info = match &self.mcp_registry.info {
            Load::Ready(info) => info.clone(),
            _ => return,
        };
        self.reset_mcp_form(cx);
        let key = info
            .name
            .rsplit('/')
            .next()
            .unwrap_or(&info.name)
            .to_string();
        let (transport, url, command) = if let Some(remote) = info.remotes.first() {
            let transport = if remote.remote_type == "sse" {
                "sse".to_string()
            } else {
                "http".to_string()
            };
            (transport, remote.url.clone(), String::new())
        } else if let Some(package) = info.packages.first() {
            let runner = match package.registry_type.as_str() {
                "npm" => format!("npx -y {}", package.identifier),
                "pypi" => format!("uvx {}", package.identifier),
                "oci" => format!("docker run -i --rm {}", package.identifier),
                other => {
                    self.fail(
                        format!("Package type \"{other}\" has no local runner; fill the command yourself."),
                        cx,
                    );
                    package.identifier.clone()
                }
            };
            ("stdio".to_string(), String::new(), runner)
        } else {
            ("stdio".to_string(), String::new(), String::new())
        };
        let env = info
            .packages
            .first()
            .map(|package| {
                package
                    .env_keys
                    .iter()
                    .map(|key| format!("{key}="))
                    .collect::<Vec<_>>()
                    .join("\n")
            })
            .unwrap_or_default();
        let headers = info
            .remotes
            .first()
            .map(|remote| {
                remote
                    .header_names
                    .iter()
                    .map(|name| format!("{name}="))
                    .collect::<Vec<_>>()
                    .join("\n")
            })
            .unwrap_or_default();
        for (field, value) in [
            (Field::Name, &key),
            (Field::Command, &command),
            (Field::Url, &url),
            (Field::Env, &env),
            (Field::Headers, &headers),
        ] {
            self.set_field(field, value, cx);
        }
        self.mcp_transport = transport.clone();
        self.mcp_transport_kind = match transport.as_str() {
            "http" => crate::McpTransportKind::Http,
            "sse" => crate::McpTransportKind::Sse,
            _ => crate::McpTransportKind::Stdio,
        };
        self.onboarding = Some(crate::InstallTab::Mcp);
        self.preview_mcp(cx);
    }

    /// Opens the server's website. Only an https link is handed to the system.
    pub(crate) fn mcp_registry_open_page(&mut self, cx: &mut Context<Self>) {
        let Some(url) = self
            .mcp_registry
            .info
            .as_ready()
            .map(|info| info.website.clone())
            .filter(|url| !url.is_empty())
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

impl Load<engine::McpRegistryInfo> {
    fn as_ready(&self) -> Option<&engine::McpRegistryInfo> {
        match self {
            Load::Ready(info) => Some(info),
            _ => None,
        }
    }
}

impl McpRegistryState {
    /// A failed page load leaves nothing more to append.
    fn has_more_stop(&mut self) {
        self.next_cursor = None;
    }
}

/// The JSON the `state` dev command reports under `mcpRegistry`.
#[cfg(feature = "devtools")]
pub(crate) fn state_value(reg: &McpRegistryState, open: bool) -> serde_json::Value {
    let error = match &reg.status {
        Load::Failed(message) => Some(message.as_str()),
        _ => None,
    };
    serde_json::json!({
        "open": open,
        "view": reg.view.key(),
        "query": reg.query,
        "status": reg.status.label(),
        "error": error,
        "count": reg.servers.len(),
        "summary": reg.summary,
        "selected": reg.selected_server().map(|server| server.name.as_str()),
        "detail": {
            "info": reg.info.label(),
            "packages": reg.info.as_ready().map(|info| info.packages.len()).unwrap_or(0),
            "remotes": reg.info.as_ready().map(|info| info.remotes.len()).unwrap_or(0),
        },
        "has_more": reg.next_cursor.is_some(),
        "loading_more": reg.loading_more,
        "seq": reg.list_seq,
    })
}

/// Search box, view buttons, results and the picked server of the MCP
/// Registry tab.
pub(crate) fn body(
    window: &mut SyncaWindow,
    _frame: &mut gpui::Window,
    cx: &mut Context<SyncaWindow>,
) -> gpui::Div {
    const VIEWS: [(McpRegistryView, &str, &str); 2] = [
        (
            McpRegistryView::Search,
            "Search",
            "Search the Official MCP Registry by name",
        ),
        (
            McpRegistryView::Browse,
            "Browse",
            "The registry's newest servers",
        ),
    ];
    let current = window.mcp_registry.view;
    let buttons = VIEWS
        .iter()
        .map(|(view, label, hint)| {
            (
                format!("mcp-registry-view-{}", view.key()),
                *label,
                *hint,
                *view == current,
            )
        })
        .collect();
    let mut body = v_flex()
        .gap_2()
        .child(Input::new(&window.mcp_registry_input))
        .child(browser::views(buttons, cx, |this, index, cx| {
            this.mcp_registry_set_view(VIEWS[index].0, cx)
        }))
        .child(list_section(&window.mcp_registry, cx));
    if let Some(detail) = detail_section(window, cx) {
        body = body.child(detail);
    }
    body
}

fn list_section(reg: &McpRegistryState, cx: &mut Context<SyncaWindow>) -> gpui::AnyElement {
    match &reg.status {
        Load::Loading => browser::loading("Searching the MCP registry…"),
        Load::Idle if reg.view == McpRegistryView::Search => browser::nothing(
            IconName::Search,
            "Search MCP servers",
            "Type a name, or switch to Browse for the newest servers.",
        ),
        Load::Idle => browser::loading("Loading…"),
        Load::Failed(message) => browser::failure(
            "mcp-registry-retry",
            message,
            "Ask the MCP registry again",
            cx.listener(|this, _, _, cx| {
                this.mcp_registry.list_seq = this.mcp_registry.list_seq.wrapping_add(1);
                this.mcp_registry.status = Load::Idle;
                this.mcp_registry_activate(cx);
            }),
            cx,
        ),
        Load::Ready(()) if reg.servers.is_empty() => browser::nothing(
            IconName::Inbox,
            "No servers found",
            "Try another word, or switch to Browse.",
        ),
        Load::Ready(()) => browser::results(
            "mcp-registry-list",
            &reg.summary,
            reg.servers.len(),
            reg.next_cursor
                .is_some()
                .then_some((reg.loading_more, "Load the next page from the registry")),
            &reg.list_scroll,
            cx,
            server_row,
            |this, cx| this.mcp_registry_load(true, cx),
        ),
    }
}

fn server_row(
    window: &mut SyncaWindow,
    index: usize,
    cx: &mut Context<SyncaWindow>,
) -> gpui::AnyElement {
    let reg = &window.mcp_registry;
    let Some(server) = reg.servers.get(index) else {
        return div().into_any_element();
    };
    let version = if server.version.is_empty() {
        "unknown version".to_string()
    } else {
        format!("v{}", server.version)
    };
    let hint = format!(
        "{} · {version}. Click to see packages, remotes and actions.",
        server.name
    );
    let title = if server.title.is_empty() {
        server.name.clone()
    } else {
        server.title.clone()
    };
    let mut suffix = Vec::new();
    if !server.version.is_empty() {
        suffix.push(Tag::secondary().small().child(version).into_any_element());
    }
    browser::row(
        ("mcp-registry-row", index),
        reg.selected == Some(index),
        title,
        server.name.clone(),
        hint,
        suffix,
        cx.listener(move |this, _, _, cx| this.mcp_registry_select(index, cx)),
        cx,
    )
    .into_any_element()
}

fn detail_section(
    window: &mut SyncaWindow,
    cx: &mut Context<SyncaWindow>,
) -> Option<gpui::AnyElement> {
    let muted = cx.theme().muted_foreground;
    let edge = cx.theme().border;
    let section = move || {
        v_flex()
            .w_full()
            .gap_2()
            .pt_2()
            .border_t_1()
            .border_color(edge)
    };
    let info = match &window.mcp_registry.info {
        Load::Ready(info) => info.clone(),
        Load::Loading => {
            return Some(
                section()
                    .child(working("Reading the server…"))
                    .into_any_element(),
            );
        }
        Load::Failed(message) => {
            return Some(
                section()
                    .child(Alert::info(
                        "mcp-registry-no-detail",
                        format!("No server detail: {message}"),
                    ))
                    .into_any_element(),
            );
        }
        Load::Idle => return None,
    };
    let reg = &window.mcp_registry;
    let selected = reg.selected_server()?;
    let mut meta = vec![selected.name.clone()];
    if !info.version.is_empty() {
        meta.push(format!("v{}", info.version));
    }
    if !info.status.is_empty() {
        meta.push(info.status.clone());
    }
    let install_tip = if info.packages.is_empty() && info.remotes.is_empty() {
        "The registry lists no package or remote for this server".to_string()
    } else {
        "Fill the MCP form from this server, then preview the plan".to_string()
    };
    let title = if info.title.is_empty() {
        info.name.clone()
    } else {
        info.title.clone()
    };
    let mut panel = section()
        .child(div().text_lg().font_semibold().child(title))
        .child(div().text_xs().text_color(muted).child(meta.join(" · ")))
        .when(!info.description.is_empty(), |panel| {
            panel.child(div().text_sm().child(info.description.clone()))
        })
        .child(
            h_flex()
                .flex_wrap()
                .gap_2()
                .child(tipped(
                    "mcp-registry-install",
                    Some(IconName::Download),
                    "Install…",
                    install_tip,
                    ButtonVariant::Primary,
                    info.packages.is_empty() && info.remotes.is_empty(),
                    cx.listener(|this, _, _, cx| this.mcp_registry_install(cx)),
                ))
                .children((!info.website.is_empty()).then(|| {
                    tipped(
                        "mcp-registry-open",
                        Some(IconName::Globe),
                        "Open website",
                        info.website.clone(),
                        ButtonVariant::Secondary,
                        false,
                        cx.listener(|this, _, _, cx| this.mcp_registry_open_page(cx)),
                    )
                })),
        );
    let lines = |title: &'static str, lines: Vec<String>| {
        v_flex()
            .gap_1()
            .child(div().text_sm().font_semibold().child(title))
            .children(
                lines
                    .into_iter()
                    .map(|line| div().text_xs().text_color(muted).child(line)),
            )
    };
    if !info.packages.is_empty() {
        let packages = info
            .packages
            .iter()
            .map(|package| {
                let mut line = format!("{} {}", package.registry_type, package.identifier);
                if !package.version.is_empty() {
                    line.push_str(&format!(" @ {}", package.version));
                }
                if !package.env_keys.is_empty() {
                    line.push_str(&format!(" · env: {}", package.env_keys.join(", ")));
                }
                line
            })
            .collect();
        panel = panel.child(lines("Packages", packages));
    }
    if !info.remotes.is_empty() {
        let remotes = info
            .remotes
            .iter()
            .map(|remote| {
                let mut line = format!("{} {}", remote.remote_type, remote.url);
                if !remote.header_names.is_empty() {
                    line.push_str(&format!(" · headers: {}", remote.header_names.join(", ")));
                }
                if !remote.variables.is_empty() {
                    line.push_str(&format!(" · variables: {}", remote.variables.join(", ")));
                }
                line
            })
            .collect();
        panel = panel.child(lines("Remotes", remotes));
    }
    Some(panel.into_any_element())
}

/// Dev commands set the search box without waiting for a keystroke.
#[cfg(feature = "devtools")]
pub(crate) fn dev_open(
    window: &mut SyncaWindow,
    view: Option<McpRegistryView>,
    query: Option<&str>,
    select: Option<usize>,
    more: bool,
    cx: &mut Context<SyncaWindow>,
) {
    window.onboarding = Some(crate::InstallTab::McpRegistry);
    if let Some(query) = query {
        window.set_field(crate::Field::McpRegistry, query, cx);
    }
    match (view, query) {
        (Some(view), _) => {
            window.mcp_registry.status = Load::Idle;
            window.mcp_registry_set_view(view, cx);
        }
        (None, Some(query)) if !query.trim().is_empty() => {
            window.mcp_registry_search_now(cx);
        }
        _ => window.mcp_registry_activate(cx),
    }
    if let Some(index) = select {
        window.mcp_registry_select(index, cx);
    }
    if more && window.mcp_registry.next_cursor.is_some() {
        window.mcp_registry_load(true, cx);
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn an_older_answer_is_recognised_by_its_sequence() {
        let mut state = McpRegistryState::new();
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

    #[test]
    fn a_failed_page_stops_the_cursor() {
        let mut state = McpRegistryState::new();
        state.next_cursor = Some("abc".into());
        state.has_more_stop();
        assert!(state.next_cursor.is_none());
    }
}
