//! The skill or MCP server page: title, actions, facts, agents, description,
//! server settings and the skill's files.

use std::hash::{DefaultHasher, Hash, Hasher};

use gpui::{
    AnyElement, App, ClipboardItem, Context, ElementId, InteractiveElement as _, IntoElement,
    ParentElement as _, ScrollHandle, SharedString, StatefulInteractiveElement as _, Styled as _,
    Window, div, prelude::FluentBuilder as _, px,
};
use gpui_kit::assets::IconName;
use gpui_kit::base::SelectableText;
use gpui_kit::component::button::{Button, ButtonVariant, ButtonVariants as _};
use gpui_kit::component::description_list::{DescriptionItem, DescriptionList};
use gpui_kit::component::group_box::{GroupBox, GroupBoxVariants as _};
use gpui_kit::component::list::ListItem;
use gpui_kit::component::menu::{ContextMenuExt as _, DropdownMenu as _, PopupMenu, PopupMenuItem};
use gpui_kit::component::tag::Tag;
use gpui_kit::component::text::TextView;
use gpui_kit::component::tree::tree;
use gpui_kit::component::{ActiveTheme as _, Icon, Sizable as _, StyledExt as _, h_flex, v_flex};

use crate::view::{empty, tip, tipped, working};
use crate::*;

/// Detail copy the pointer can select.
pub(crate) fn selectable(
    id: impl Into<ElementId>,
    text: impl Into<SharedString>,
) -> SelectableText {
    SelectableText::new(id, text)
}

/// `text` as a Markdown code block, so output and source files keep their
/// lines and stay selectable. The fence is longer than any inside the text.
pub(crate) fn fenced(text: &str) -> String {
    let mut longest = 0;
    let mut run = 0;
    for ch in text.chars() {
        run = if ch == '`' { run + 1 } else { 0 };
        longest = longest.max(run);
    }
    let fence = "`".repeat(longest.max(2) + 1);
    format!("{fence}text\n{text}\n{fence}")
}

/// Command output or a plain file, selectable and copyable.
pub(crate) fn output(id: impl Into<SharedString>, text: &str) -> TextView {
    TextView::markdown(ElementId::Name(id.into()), fenced(text)).selectable(true)
}

fn content_id(prefix: &str, path: &str) -> SharedString {
    let mut hasher = DefaultHasher::new();
    path.hash(&mut hasher);
    format!("{prefix}-{:x}", hasher.finish()).into()
}

/// A file preview: front matter as a list and the Markdown below it, any other
/// file as it is.
pub(crate) fn file_body(path: &str, content: &str, width: f32) -> AnyElement {
    if !path.ends_with(".md") {
        let text = if path.is_empty() {
            "Select a file"
        } else {
            content
        };
        return output(content_id("skill-text", path), text).into_any_element();
    }
    let (metadata, body) = markdown_with_metadata(content);
    let mut column = v_flex().w_full().gap_3();
    if let Some(rows) = metadata {
        // Keys such as `disable-model-invocation` need about 180px. A narrow
        // pane puts the key above its value.
        let list = if width < 420. {
            DescriptionList::vertical()
        } else {
            DescriptionList::horizontal().label_width(px(184.))
        };
        column = column.child(
            list.columns(1).children(
                rows.into_iter()
                    .map(|(key, value)| DescriptionItem::new(key).value(value)),
            ),
        );
    }
    column
        .child(
            TextView::markdown(ElementId::Name(content_id("markdown", path)), body)
                .selectable(true)
                .on_link_click(|url, _, _, _| {
                    if url.starts_with("http://") || url.starts_with("https://") {
                        ns_ui::open_url(url);
                    }
                }),
        )
        .into_any_element()
}

pub(crate) fn page(
    window: &mut SyncaWindow,
    content_w: f32,
    frame: &mut Window,
    cx: &mut Context<SyncaWindow>,
) -> AnyElement {
    let selected = window
        .selected
        .filter(|index| window.entries.get(*index).is_some());
    let Some(index) = selected else {
        if window.busy {
            return working("Loading the inventory…").into_any_element();
        }
        return if window.scope == Scope::Project && window.dir().is_none() {
            empty(
                IconName::Folder,
                "No workspace selected",
                Some("Pick or add a workspace folder to list its skills and MCP servers."),
            )
        } else if window.entries.is_empty() && window.status == "Load failed" {
            empty(
                IconName::Inbox,
                "Could not load",
                Some("Fix the problem shown above, then press Reload."),
            )
        } else if window.entries.is_empty() {
            empty(
                IconName::Inbox,
                "Nothing here yet",
                Some("Use Install… to add a skill or an MCP server."),
            )
        } else {
            empty(IconName::Package, "Select a skill or an MCP server", None)
        }
        .into_any_element();
    };
    let skill = window.entries[index].kind == Kind::Skill;
    if skill {
        // The tree, the default file and its preview are read once per
        // selection; a repaint reuses them.
        let key = (window.entries_gen, index);
        if window.skill_files.key != key {
            window.skill_files = window.skill_files_for(index, cx);
            window.fill_tree(cx);
        }
    }
    let layout = detail_layout(content_w);
    let entry = &window.entries[index];
    let kind_label = if skill { "Skill" } else { "MCP server" };
    let scope_label = if window.scope == Scope::Project {
        "workspace"
    } else {
        "user"
    };
    let location = entry
        .paths
        .first()
        .map(|path| ns_ui::display_path(path))
        .unwrap_or_else(|| "not installed".into());

    let title =
        h_flex()
            .w_full()
            .items_start()
            .gap_3()
            .child(
                h_flex()
                    .size(px(40.))
                    .flex_shrink_0()
                    .justify_center()
                    .rounded(cx.theme().radius)
                    .bg(cx.theme().muted)
                    .child(Icon::new(if skill {
                        IconName::BookOpen
                    } else {
                        IconName::Plug
                    })),
            )
            .child(
                v_flex()
                    .flex_1()
                    .min_w_0()
                    .gap_1()
                    .child(
                        h_flex()
                            .gap_2()
                            .flex_wrap()
                            .child(
                                div().min_w_0().flex_1().text_lg().font_semibold().child(
                                    selectable(("detail-title", index), entry.title.clone()),
                                ),
                            )
                            .child(origin_tag(index, entry, cx))
                            .when(entry.mismatch, |row| {
                                row.child(
                                    ns_ui::soft_tag(ns_ui::Tone::Warn, cx)
                                        .small()
                                        .child("Out of sync"),
                                )
                            }),
                    )
                    .child(
                        div()
                            .text_xs()
                            .text_color(cx.theme().muted_foreground)
                            .child(selectable(
                                ("detail-meta", index),
                                format!("{kind_label} · {scope_label} scope · {location}"),
                            )),
                    ),
            );

    let synced_color = match entry.synced {
        Some(synced) if !entry.links.is_empty() && synced == entry.links.len() => {
            Some(cx.theme().success)
        }
        Some(_) if !entry.links.is_empty() => Some(cx.theme().warning),
        _ => None,
    };
    let fact = |name: &'static str, value: String, color, hint: Option<String>| {
        let text = div()
            .id(SharedString::from(format!("fact-{name}")))
            .font_semibold()
            .when_some(color, |this, color| this.text_color(color))
            .child(selectable(
                SharedString::from(format!("detail-{name}-{index}")),
                value,
            ))
            .when_some(hint, |this, hint| this.tooltip(tip(hint)));
        DescriptionItem::new(name).value(text.into_any_element())
    };
    let (state, state_color) = if entry.mismatch {
        ("Out of sync", cx.theme().warning)
    } else {
        ("In sync", cx.theme().success)
    };
    let facts = DescriptionList::vertical()
        .columns(layout.card_cols as usize)
        .child(fact("Scope", scope_label.into(), None, None))
        .child(fact("Sync state", state.into(), Some(state_color), None))
        .child(fact(
            "Synced agents",
            synced_agents_label(entry),
            synced_color,
            Some(
                "Agent links whose copy matches the hub. A dash means the CLI did not report the hub hash."
                    .into(),
            ),
        ))
        .child(fact(
            "Tokens",
            entry_tokens_label(entry).to_string(),
            None,
            entry.tokens.map(|_| tokens_tip(entry)),
        ));
    let agents = agents_box(entry, window.machine.is_none(), cx);
    let facts = if layout.agents_beside {
        h_flex()
            .w_full()
            .items_start()
            .gap_3()
            .child(div().flex_1().min_w_0().child(facts))
            .child(div().w(px(280.)).flex_shrink_0().child(agents))
    } else {
        v_flex().w_full().gap_3().child(facts).child(agents)
    };

    let mut body = v_flex()
        .w_full()
        .gap_3()
        .child(title)
        .child(actions(entry, cx))
        .child(facts);
    if !entry.description.is_empty() {
        body = body.child(
            GroupBox::new()
                .fill()
                .title("About")
                .child(div().text_sm().child(selectable(
                    ("detail-about", index),
                    entry.description.clone(),
                ))),
        );
    }
    if let Some(section) = server_box(index, entry, cx) {
        body = body.child(section);
    }
    if skill && (window.skill_files.root.is_some() || window.machine.is_some()) {
        body = body.child(
            v_flex()
                .w_full()
                .flex_shrink_0()
                .gap_2()
                .child(div().text_sm().font_semibold().child("Files"))
                .child(
                    div()
                        .h(px(layout.file_pane_h))
                        .child(files(window, content_w, layout, frame, cx)),
                ),
        );
    }
    body.into_any_element()
}

/// The `remote` / `local` tag near the title, with where the entry came from.
fn origin_tag(index: usize, entry: &Entry, cx: &App) -> gpui::Stateful<gpui::Div> {
    let hint = match entry.kind {
        Kind::Mcp => engine::mcp_origin_tip(
            entry.origin,
            entry.source.as_deref(),
            entry.source_type.as_deref(),
            entry.source_version.as_deref(),
        ),
        Kind::Skill => engine::origin_tip(
            entry.origin,
            entry.source.as_deref(),
            entry.source_type.as_deref(),
        ),
    };
    let tag = if entry.origin == engine::Origin::Remote {
        ns_ui::soft_tag(ns_ui::Tone::Accent, cx)
    } else {
        Tag::secondary()
    };
    div()
        .id(("detail-origin", index))
        .flex_none()
        .tooltip(tip(hint))
        .child(tag.small().child(entry.origin.label()))
}

/// One primary action; the rest are quiet. Remove sits after a divider and is
/// an outline, so it never reads as the main button. It deletes the whole
/// selection of this kind.
fn actions(entry: &Entry, cx: &mut Context<SyncaWindow>) -> gpui::Div {
    let kind = entry.kind;
    let skill = kind == Kind::Skill;
    let (sync_id, target, remove_id, remove_tip) = if skill {
        (
            "sync-one",
            Target::Skills,
            "remove",
            "Delete the canonical copy and every agent link. This cannot be undone.",
        )
    } else {
        (
            "sync-mcp",
            Target::Mcp,
            "remove-mcp",
            "Delete the hub entry and every agent config. This cannot be undone.",
        )
    };
    let updatable = entry.origin == engine::Origin::Remote && (skill || entry.source.is_some());
    let update = updatable.then(|| {
        let name = entry.key.clone();
        let hint = if skill {
            match entry.source.as_deref() {
                Some(source) => format!("Check {source} for a newer version (preview first)"),
                None => "Check for a newer version (preview first)".to_string(),
            }
        } else {
            format!(
                "Re-read {} for a newer version (preview first)",
                entry.source.as_deref().unwrap_or("the registry")
            )
        };
        tipped(
            if skill {
                "update-one"
            } else {
                "update-one-mcp"
            },
            Some(IconName::RefreshCw),
            "Update",
            hint,
            ButtonVariant::Secondary,
            false,
            cx.listener(move |this, _, _, cx| {
                if skill {
                    this.plan_updates(vec![name.clone()], cx);
                } else {
                    this.plan_mcp_updates(vec![name.clone()], cx);
                }
            }),
        )
    });
    let name = entry.key.clone();
    h_flex()
        .w_full()
        .gap_2()
        .flex_wrap()
        .child(
            Button::new(sync_id)
                .primary()
                .small()
                .icon(IconName::Repeat)
                .label("Sync this")
                .on_click(cx.listener(move |this, _, _, cx| {
                    this.plan_sync(target, Some(name.clone()), cx)
                })),
        )
        .children(update)
        .child(div().w(px(1.)).h(px(20.)).bg(cx.theme().border))
        .child(tipped(
            remove_id,
            Some(IconName::Trash),
            "Remove…",
            remove_tip,
            ButtonVariant::Secondary,
            false,
            cx.listener(move |this, _, _, cx| {
                let keys = this.target_keys(kind);
                if !keys.is_empty() {
                    this.ask_remove(keys, kind, cx);
                }
            }),
        ))
}

/// The per-agent menu copies or reveals that agent's path. Removing one agent
/// stays on the CLI. The app's Remove deletes the whole entry.
fn agent_menu(menu: PopupMenu, path: &str, here: bool) -> PopupMenu {
    let copy = path.to_string();
    let reveal = path.to_string();
    let menu = menu.item(
        PopupMenuItem::new("Copy path")
            .icon(IconName::Copy)
            .on_click(move |_, _, cx| {
                cx.write_to_clipboard(ClipboardItem::new_string(copy.clone()));
            }),
    );
    // Finder only shows this Mac's files.
    if !here {
        return menu;
    }
    menu.item(
        PopupMenuItem::new("Reveal in Finder")
            .icon(IconName::FolderOpen)
            .on_click(move |_, _, _| ns_ui::reveal(&reveal)),
    )
}

/// Agents the entry is installed for: the count in the title, one button each.
/// A status mark says synced, drifted or unknown; a click or a right click
/// opens the per-agent actions.
fn agents_box(entry: &Entry, here: bool, cx: &mut Context<SyncaWindow>) -> GroupBox {
    let mut tags = h_flex().flex_wrap().gap_2();
    if entry.links.is_empty() {
        tags = tags.child(
            div()
                .text_sm()
                .text_color(cx.theme().muted_foreground)
                .child("Not installed"),
        );
    }
    for (index, link) in entry.links.iter().enumerate() {
        let (mark, color, hint) = match link.synced {
            Some(true) => (IconName::Check, cx.theme().success, "Matches the hub"),
            Some(false) => (
                IconName::TriangleAlert,
                cx.theme().warning,
                "Drifted from the hub",
            ),
            None => (
                IconName::CircleQuestionMark,
                cx.theme().muted_foreground,
                "Sync state unknown",
            ),
        };
        let path = link.path.clone();
        let right = link.path.clone();
        tags = tags.child(
            div()
                .id(("agent", index))
                .context_menu(move |menu, _, _| agent_menu(menu, &right, here))
                .child(
                    Button::new(("agent-menu", index))
                        .outline()
                        .small()
                        .icon(Icon::new(mark).text_color(color))
                        .label(link.agent.clone())
                        .dropdown_caret(true)
                        .tooltip(format!("{hint}. Actions for {}", link.agent))
                        .dropdown_menu(move |menu, _, _| agent_menu(menu, &path, here)),
                ),
        );
    }
    GroupBox::new()
        .fill()
        .title(format!("Agents ({})", entry.links.len()))
        .child(tags)
}

/// The Server section of an MCP entry: a transport tag, the endpoint or
/// command, enabled state, env/header names and the recorded provenance.
/// Values were masked by the CLI, so only names are shown here.
fn server_box(index: usize, entry: &Entry, cx: &App) -> Option<GroupBox> {
    let spec = entry.server.as_ref()?;
    let muted = cx.theme().muted_foreground;
    let transport = match spec.transport.as_deref() {
        Some("http") => ns_ui::soft_tag(ns_ui::Tone::Accent, cx).child("HTTP"),
        Some("sse") => ns_ui::soft_tag(ns_ui::Tone::Accent, cx).child("SSE"),
        Some("stdio") => Tag::secondary().child("stdio"),
        _ => Tag::secondary().child("unknown"),
    };
    let mut rows = v_flex().gap_1().text_sm();
    rows = match &spec.endpoint {
        Some(endpoint) => rows.child(selectable(("detail-endpoint", index), endpoint.clone())),
        None => rows.child(
            div()
                .text_color(muted)
                .child("No endpoint or command recorded"),
        ),
    };
    let mut facts: Vec<String> = vec![match spec.enabled {
        Some(true) => "Enabled".into(),
        Some(false) => "Disabled".into(),
        None => "Enabled state unknown".into(),
    }];
    if !spec.env_keys.is_empty() {
        facts.push(format!("env: {}", spec.env_keys.join(", ")));
    }
    if !spec.header_keys.is_empty() {
        facts.push(format!("headers: {}", spec.header_keys.join(", ")));
    }
    rows = rows.child(div().text_color(muted).child(facts.join(" · ")));
    if let Some(source) = &entry.source {
        let mut line = format!("Installed from {source}");
        if let Some(version) = &entry.source_version {
            line.push_str(&format!("@{version}"));
        }
        if let Some(kind) = &entry.source_type {
            line.push_str(&format!(" ({kind})"));
        }
        rows = rows.child(div().text_color(muted).child(line));
    }
    Some(
        GroupBox::new()
            .fill()
            .title(h_flex().gap_2().child("Server").child(transport.small()))
            .child(rows),
    )
}

/// Kit's tree of the skill folder beside the open file. `SKILL.md` opens until
/// a row is picked. The caller fixes the section height; the preview scrolls
/// inside it.
fn files(
    window: &mut SyncaWindow,
    content_w: f32,
    layout: DetailLayout,
    frame: &Window,
    cx: &mut Context<SyncaWindow>,
) -> gpui::Div {
    let files = &window.skill_files;
    let root = files.root.as_deref().unwrap_or("");
    let open = chosen_file(root, &window.file_path, &files.items);
    let content = if !open.is_empty() && window.file_path == open && !window.file_preview.is_empty()
    {
        window.file_preview.clone()
    } else if open.is_empty() {
        "Select a file".to_string()
    } else if open == files.default_open {
        files.default_preview.clone()
    } else if window.machine.is_some() {
        LOADING.to_string()
    } else {
        read_preview(&open)
    };
    let label = if open.is_empty() {
        "No file".to_string()
    } else {
        relative_label(root, &open)
    };
    let stacked = layout.files_stacked;
    let _ = frame;
    let browser = div()
        .when(stacked, |tree| tree.w_full().h(px(layout.tree_h)))
        .when(!stacked, |tree| tree.w(px(layout.tree_w)).h_full())
        .flex_shrink_0()
        .rounded(cx.theme().radius)
        .border_1()
        .border_color(cx.theme().border)
        .p_1()
        .child(if files.items.is_empty() {
            let waiting = window.machine.is_some() && files.root.is_none();
            let text = if waiting { LOADING } else { "No files" };
            div().p_2().text_sm().child(text).into_any_element()
        } else {
            tree(&window.tree, |index, entry, selected, _, _| {
                let item = entry.item();
                ListItem::new(index).selected(selected).child(
                    h_flex()
                        .pl(px(12. * entry.depth() as f32))
                        .gap_2()
                        .child(
                            Icon::new(if !entry.is_folder() {
                                IconName::File
                            } else if entry.is_expanded() {
                                IconName::FolderOpen
                            } else {
                                IconName::Folder
                            })
                            .small(),
                        )
                        .child(
                            div()
                                .min_w_0()
                                .truncate()
                                .text_sm()
                                .child(item.label.clone()),
                        ),
                )
            })
            .into_any_element()
        });
    let scroll = window.file_scroll.clone();
    let reveal = open.clone();
    let preview_w = if stacked {
        content_w
    } else {
        content_w - layout.tree_w - 12.
    };
    let preview = v_flex()
        .flex_1()
        .min_w_0()
        .min_h_0()
        .gap_2()
        .child(
            h_flex()
                .flex_none()
                .gap_2()
                .child(
                    div()
                        .flex_1()
                        .min_w_0()
                        .truncate()
                        .text_xs()
                        .text_color(cx.theme().muted_foreground)
                        .child(label),
                )
                .when(!reveal.is_empty() && window.machine.is_none(), |row| {
                    row.child(
                        Button::new("file-reveal")
                            .ghost()
                            .small()
                            .icon(IconName::FolderOpen)
                            .tooltip("Reveal")
                            .on_click(move |_, _, _| ns_ui::reveal(&reveal)),
                    )
                }),
        )
        .child(nested_scroll(
            "file-scroll",
            &scroll,
            file_body(&open, &content, preview_w),
        ));
    let row = if stacked {
        v_flex()
    } else {
        h_flex().items_stretch()
    };
    row.h_full().gap_3().child(browser).child(preview)
}

/// A scroller inside the page: it keeps the wheel while it can move and hands
/// it to the page at either end.
pub(crate) fn nested_scroll(
    id: &'static str,
    handle: &ScrollHandle,
    child: impl IntoElement,
) -> gpui::Stateful<gpui::Div> {
    let keep = handle.clone();
    div()
        .id(id)
        .flex_1()
        .min_h_0()
        .overflow_y_scroll()
        .track_scroll(handle)
        .on_scroll(move |event, window, cx| contain_scroll(&keep, event, window, cx))
        .child(child)
}
