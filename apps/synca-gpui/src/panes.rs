//! Settings, Activity, Update, the Install dialog's forms and the plan.

use gpui::{
    AnyElement, AppContext as _, Context, InteractiveElement as _, IntoElement, ParentElement as _,
    SharedString, StatefulInteractiveElement as _, Styled as _, Window, div,
    prelude::FluentBuilder as _, px,
};
use gpui_kit::assets::IconName;
use gpui_kit::component::accordion::Accordion;
use gpui_kit::component::alert::Alert;
use gpui_kit::component::button::{Button, ButtonVariants as _};
use gpui_kit::component::description_list::{DescriptionItem, DescriptionList};
use gpui_kit::component::input::{Input, Textarea};
use gpui_kit::component::radio::{Radio, RadioGroup};
use gpui_kit::component::setting::{SettingGroup, SettingItem, SettingPage, Settings};
use gpui_kit::component::switch::Switch;
use gpui_kit::component::tab::{Tab, TabBar};
use gpui_kit::component::{ActiveTheme as _, Sizable as _, StyledExt as _, h_flex, v_flex};

use crate::view::{empty, tip, tipped};
use crate::*;

pub(crate) fn check_for_updates(this: &mut SyncaWindow, cx: &mut Context<SyncaWindow>) {
    this.run(
        vec!["update".into(), "--check".into(), "--json".into()],
        "ok",
        cx,
        After::Update,
    );
}

fn ask_install_update(this: &mut SyncaWindow, cx: &mut Context<SyncaWindow>) {
    this.ask_for(
        "Install the synca update?",
        "This replaces the synca binary on this machine.",
        "Install",
        Pending::InstallUpdate,
        cx,
    );
}

fn update_buttons(
    url: &str,
    ready: bool,
    again: &'static str,
    entity: &gpui::Entity<SyncaWindow>,
) -> gpui::Div {
    let check = entity.clone();
    let install = entity.clone();
    let url = url.to_string();
    h_flex()
        .flex_wrap()
        .gap_2()
        .child(
            Button::new("check-update")
                .small()
                .outline()
                .icon(IconName::RefreshCw)
                .label(again)
                .on_click(move |_, _, cx| {
                    check.update(cx, check_for_updates);
                }),
        )
        .when(!url.is_empty(), |row| {
            row.child(
                Button::new("open-release")
                    .small()
                    .outline()
                    .icon(IconName::ExternalLink)
                    .label("Open release page")
                    .on_click(move |_, _, _| ns_ui::open_url(&url)),
            )
        })
        .when(ready, |row| {
            row.child(
                Button::new("install-update")
                    .small()
                    .primary()
                    .icon(IconName::Download)
                    .label("Install update")
                    .on_click(move |_, _, cx| {
                        install.update(cx, ask_install_update);
                    }),
            )
        })
}

/// Kit's settings page: the update group and the provider group.
pub(crate) fn settings_body(
    window: &mut SyncaWindow,
    content_w: f32,
    cx: &mut Context<SyncaWindow>,
) -> AnyElement {
    let entity = cx.entity();
    let checked = !window.update_text.is_empty();
    let clean = if checked {
        clean_output(&mut window.update_clean, &window.update_text)
    } else {
        SharedString::default()
    };
    let version = if window.version.is_empty() {
        "unknown".to_string()
    } else {
        window.version.clone()
    };
    let (url, ready, busy) = (window.update_url.clone(), window.update_ready, window.busy);
    let update = entity.clone();
    let updates = SettingGroup::new()
        .title("Updates")
        .item(SettingItem::render(move |_, _, cx| {
            v_flex()
                .w_full()
                .gap_2()
                .when(!checked && !busy, |column| {
                    column.child(Alert::info(
                        "update-hint",
                        "Check whether synca is already up to date.",
                    ))
                })
                .child(
                    // Stacked: a label beside it leaves no room in a narrow window.
                    DescriptionList::vertical()
                        .columns(1)
                        .child(DescriptionItem::new("Installed").value(version.clone())),
                )
                .when(checked, |column| {
                    column.child(detail::output("update-out", &clean))
                })
                .child(update_buttons(&url, ready, "Check for updates", &update))
                .text_color(cx.theme().foreground)
        }));
    let (light, appearance_entity) = (window.light, entity.clone());
    let appearance = SettingGroup::new()
        .title("Appearance")
        .item(SettingItem::render(move |_, _, _| {
            let entity = appearance_entity.clone();
            Switch::new("light-appearance")
                .checked(light)
                .label("Light appearance")
                .on_click(move |light: &bool, _, cx| {
                    let light = *light;
                    entity.update(cx, |this, cx| this.set_light(light, cx));
                })
        }));
    let providers = providers::group(window, content_w, cx);
    Settings::new("settings")
        .searchable(false)
        // A narrow window needs the room for the page itself.
        .sidebar_width(px(if content_w < 420. { 132. } else { 160. }))
        .sidebar_size_range(px(132.)..px(360.))
        .page(
            SettingPage::new("General")
                .group(updates)
                .group(appearance)
                .group(providers),
        )
        .into_any_element()
}

pub(crate) fn update_body(window: &mut SyncaWindow, cx: &mut Context<SyncaWindow>) -> AnyElement {
    let clean = clean_output(&mut window.update_clean, &window.update_text);
    v_flex()
        .gap_2()
        .child(detail::output("update-out", &clean))
        .child(update_buttons(
            &window.update_url,
            window.update_ready,
            "Check again",
            &cx.entity(),
        ))
        .into_any_element()
}

pub(crate) fn activity_body(window: &mut SyncaWindow, cx: &mut Context<SyncaWindow>) -> AnyElement {
    let mut body = v_flex().w_full().gap_2().child(
        h_flex()
            .flex_wrap()
            .gap_2()
            .child(
                Button::new("clear-activity")
                    .small()
                    .outline()
                    .icon(IconName::Trash)
                    .label("Clear Activity")
                    .on_click(cx.listener(|this, _, _, cx| {
                        this.ask_for(
                            "Clear the activity log?",
                            "The command history file is emptied.",
                            "Clear",
                            Pending::ClearActivity,
                            cx,
                        );
                    })),
            )
            .child(
                Button::new("activity-earlier")
                    .small()
                    .outline()
                    .icon(IconName::RotateCcwClock)
                    .label("Earlier")
                    .on_click(cx.listener(|this, _, _, cx| {
                        this.activity_limit = this.activity_limit.saturating_add(40).min(400);
                        this.load_activity();
                        cx.notify();
                    })),
            ),
    );
    if window.activity.is_empty() {
        return body
            .child(empty(
                IconName::RotateCcwClock,
                "No commands yet",
                Some("A sync, install, or update shows up here."),
            ))
            .into_any_element();
    }
    let open = window.activity_open;
    let ids: Vec<i64> = window.activity.iter().map(|entry| entry.id).collect();
    let entity = cx.entity();
    let mut list = Accordion::new("activity").on_toggle_click(move |shown, _, cx| {
        let picked = shown.first().and_then(|&at| ids.get(at)).copied();
        entity.update(cx, |this, cx| {
            this.activity_open = picked;
            cx.notify();
        });
    });
    for entry in &window.activity {
        let shown = open == Some(entry.id);
        let summary = format!(
            "{}  {}  exit {}",
            entry.status,
            shown_scope(&entry.scope),
            entry.exit
        );
        let title = v_flex()
            .min_w_0()
            .overflow_hidden()
            .child(
                div()
                    .text_xs()
                    .text_color(cx.theme().muted_foreground)
                    .child(summary),
            )
            .child(div().truncate().text_sm().child(entry.command.clone()));
        // Only the open row strips and lays out its output.
        let output = (shown && !entry.output.is_empty()).then(|| {
            detail::output(
                format!("activity-out-{}", entry.id),
                &ns_ui::strip_ansi(&entry.output),
            )
        });
        list = list.item(|item| item.title(title).open(shown).children(output));
    }
    body = body.child(list);
    body.into_any_element()
}

/// The Install dialog: four tabs, each keeping its own fields.
pub(crate) fn install_dialog(
    window: &mut SyncaWindow,
    tab: InstallTab,
    frame: &mut Window,
    cx: &mut Context<SyncaWindow>,
) -> gpui::Div {
    const TABS: [(InstallTab, &str); 4] = [
        (InstallTab::Skill, "Skill"),
        (InstallTab::Mcp, "MCP server"),
        (InstallTab::Registry, "Registry"),
        (InstallTab::McpRegistry, "MCP Registry"),
    ];
    let entity = cx.entity();
    // The four full names need about 400 points.
    let narrow = f32::from(frame.viewport_size().width) < 460.;
    let strip = TabBar::new("install-tabs")
        .segmented()
        .when(narrow, |strip| strip.small())
        .selected_index(TABS.iter().position(|(item, _)| *item == tab).unwrap_or(0))
        .children(TABS.map(|(tab, label)| {
            Tab::new().label(if narrow && tab == InstallTab::Mcp {
                "MCP"
            } else {
                label
            })
        }))
        .on_click(move |index: &usize, _, cx| {
            let tab = TABS[*index].0;
            entity.update(cx, |this, cx| this.pick_install_tab(tab, cx));
        });
    let form = match tab {
        InstallTab::Skill => skill_form(window, cx),
        InstallTab::Mcp => mcp_form(window, cx),
        InstallTab::Registry => registry::body(window, frame, cx),
        InstallTab::McpRegistry => mcp_registry::body(window, frame, cx),
    };
    v_flex()
        .w_full()
        .gap_3()
        .children(window.failure_strip(frame, cx))
        .child(
            div()
                .text_sm()
                .text_color(cx.theme().muted_foreground)
                .child(tab.detail()),
        )
        .child(strip)
        .child(form)
}

fn label(text: &'static str) -> gpui::Div {
    div().text_sm().font_semibold().child(text)
}

/// Under the env and header fields: what a name without a value does.
fn kept_note(color: gpui::Hsla) -> gpui::Div {
    div()
        .text_xs()
        .text_color(color)
        .child("If this server exists, a blank value keeps the stored one.")
}

fn skill_form(window: &mut SyncaWindow, cx: &mut Context<SyncaWindow>) -> gpui::Div {
    const KINDS: [(SkillSourceKind, &str); 4] = [
        (SkillSourceKind::Local, "Local folder"),
        (SkillSourceKind::Remote, "Remote Git"),
        (SkillSourceKind::SkillsSh, "Skills.sh link"),
        (SkillSourceKind::Json, "JSON"),
    ];
    let kind = window.skill_source_kind;
    let entity = cx.entity();
    v_flex()
        .gap_2()
        .child(label("Source"))
        .child(
            RadioGroup::horizontal("skill-source-kind")
                .selected_index(KINDS.iter().position(|(item, _)| *item == kind))
                .children(
                    KINDS.map(|(_, text)| Radio::new(SharedString::from(text)).label(text)),
                )
                .on_click(move |index: &usize, _, cx| {
                    let kind = KINDS[*index].0;
                    entity.update(cx, |this, cx| {
                        this.skill_source_kind = kind;
                        cx.notify();
                    });
                }),
        )
        .child(Input::new(&window.source_input))
        .child(
            div()
                .text_xs()
                .text_color(cx.theme().muted_foreground)
                .child(match kind {
                    SkillSourceKind::Local => "Folder containing SKILL.md.",
                    SkillSourceKind::Remote => {
                        "GitHub, GitLab, or git URL. Cloned temporarily for preview and install."
                    }
                    SkillSourceKind::SkillsSh => {
                        "Paste the repository URL from skills.sh. The CLI resolves the remote repository."
                    }
                    SkillSourceKind::Json => {
                        r#"JSON descriptor, for example {"source":"owner/repo"}."#
                    }
                }),
        )
        .child(
            h_flex()
                .flex_wrap()
                .gap_2()
                .pt_2()
                .child(
                    Button::new("preview-install")
                        .primary()
                        .icon(IconName::Eye)
                        .label("Preview install")
                        .on_click(cx.listener(|this, _, _, cx| this.preview_install(cx))),
                )
                .when(kind == SkillSourceKind::Local, |row| {
                    row.child(
                        Button::new("browse-skill")
                            .outline()
                            .icon(IconName::Folder)
                            .label("Choose folder")
                            .on_click(cx.listener(|_this, _, _, cx| {
                                cx.spawn(async move |this, cx| {
                                    let picked = cx
                                        .background_spawn(async {
                                            ns_ui::choose_folder("Choose a skill folder")
                                        })
                                        .await;
                                    this.update(cx, |this, cx| {
                                        if let Some(path) = picked {
                                            this.set_field(
                                                Field::Source,
                                                path.trim_end_matches('/'),
                                                cx,
                                            );
                                        }
                                    })
                                    .ok();
                                })
                                .detach();
                            })),
                    )
                }),
        )
}

fn mcp_form(window: &mut SyncaWindow, cx: &mut Context<SyncaWindow>) -> gpui::Div {
    const TRANSPORTS: [(McpTransportKind, &str, &str); 4] = [
        (McpTransportKind::Stdio, "stdio", "Local"),
        (McpTransportKind::Http, "http", "HTTP"),
        (McpTransportKind::Sse, "sse", "SSE"),
        (McpTransportKind::Json, "json", "JSON"),
    ];
    let transport = window.mcp_transport_kind;
    let remote = transport != McpTransportKind::Stdio;
    let json = transport == McpTransportKind::Json;
    let entity = cx.entity();
    let muted = cx.theme().muted_foreground;
    let hinted = |id: &'static str, text: &'static str, hint: &'static str| {
        div().id(id).tooltip(tip(hint)).child(label(text))
    };
    v_flex()
        .gap_2()
        .child(label("Identity"))
        .child(Input::new(&window.name_input))
        .child(label("Connection"))
        .child(
            TabBar::new("mcp-transport")
                .segmented()
                .selected_index(
                    TRANSPORTS
                        .iter()
                        .position(|(item, _, _)| *item == transport)
                        .unwrap_or(0),
                )
                .children(TRANSPORTS.map(|(_, _, text)| Tab::new().label(text)))
                .on_click(move |index: &usize, _, cx| {
                    let (kind, key, _) = TRANSPORTS[*index];
                    entity.update(cx, |this, cx| {
                        this.mcp_transport_kind = kind;
                        this.mcp_transport = key.to_string();
                        cx.notify();
                    });
                }),
        )
        .when(json, |form| {
            form.child(label("JSON config"))
                .child(Textarea::new(&window.mcp_config_input))
        })
        .when(!json && !remote, |form| {
            form.child(label("Command"))
                .child(Input::new(&window.command_input))
        })
        .when(!json && remote, |form| {
            form.child(label("Endpoint URL"))
                .child(Input::new(&window.url_input))
        })
        .when(!json, |form| {
            form.child(hinted(
                "mcp-env-label",
                "Environment (KEY=VALUE per line)",
                "One KEY=VALUE per line. Values are never shown in plans, logs or the detail pane.",
            ))
            .child(kept_note(muted))
            .child(Textarea::new(&window.mcp_env_input))
            .child(hinted(
                "mcp-headers-label",
                "Headers (NAME=VALUE per line)",
                "One NAME=VALUE per line, for remote servers that need them. Values are never shown in plans, logs or the detail pane.",
            ))
            .child(kept_note(muted))
            .child(Textarea::new(&window.mcp_headers_input))
        })
        .child(
            Switch::new("mcp-enabled")
                .checked(window.mcp_enabled)
                .label("Enabled for agent sync")
                .on_click({
                    let entity = cx.entity();
                    move |on: &bool, _, cx| {
                        let on = *on;
                        entity.update(cx, |this, cx| {
                            this.mcp_enabled = on;
                            cx.notify();
                        });
                    }
                }),
        )
        .child(
            h_flex().child(
                Button::new("preview-mcp")
                    .primary()
                    .icon(IconName::Eye)
                    .label("Preview configuration")
                    .on_click(cx.listener(|this, _, _, cx| this.preview_mcp(cx))),
            ),
        )
}

/// The dry-run plan: what would change, the conflicts to decide, and Apply.
pub(crate) fn plan_body(
    window: &mut SyncaWindow,
    frame: &Window,
    cx: &mut Context<SyncaWindow>,
) -> gpui::Div {
    if let Some(output) = window.plan.as_ref().map(|plan| plan.output.as_str())
        && window.plan_clean.is_none()
    {
        let clean = ns_ui::strip_ansi(output);
        window.plan_clean = Some(SharedString::from(clean));
    }
    let failures = window.failure_strip(frame, cx);
    let Some(plan) = window.plan.as_ref() else {
        return v_flex().child(empty(
            IconName::ListChecks,
            "No plan yet",
            Some("Preview a sync, an install, or an MCP change first."),
        ));
    };
    let counts = plan.chips.iter().map(|(kind, count)| {
        // Spaces let a long kind wrap between words.
        DescriptionItem::new(kind.replace('_', " ")).value(count.to_string())
    });
    let mut body = v_flex().w_full().gap_3().children(failures).child(
        DescriptionList::horizontal()
            .columns(1)
            .child(DescriptionItem::new("Plan").value(plan.title.clone()))
            .children(counts),
    );
    if !plan.notes.is_empty() {
        let mut notes = v_flex().gap_1().child(label("Notes"));
        for note in &plan.notes {
            notes = notes.child(
                div()
                    .text_xs()
                    .text_color(cx.theme().muted_foreground)
                    .child(note.clone()),
            );
        }
        body = body.child(notes);
    }
    const POLICIES: [Policy; 3] = [Policy::Skip, Policy::KeepSource, Policy::KeepTarget];
    for (index, conflict) in plan.conflicts.iter().enumerate() {
        let name = format!(
            "{} {}",
            if conflict.skill { "skill" } else { "mcp" },
            conflict.key
        );
        let entity = cx.entity();
        body = body.child(
            v_flex().gap_1().child(div().text_sm().child(name)).child(
                RadioGroup::horizontal(("policy", index))
                    .selected_index(
                        POLICIES
                            .iter()
                            .position(|policy| *policy == conflict.policy),
                    )
                    .children(POLICIES.map(|policy| {
                        Radio::new(SharedString::from(format!(
                            "pol-{index}-{}",
                            policy.as_str()
                        )))
                        .label(policy.label())
                    }))
                    .on_click(move |at: &usize, _, cx| {
                        let policy = POLICIES[*at];
                        entity.update(cx, |this, cx| {
                            if let Some(plan) = this.plan.as_mut()
                                && let Some(item) = plan.conflicts.get_mut(index)
                            {
                                item.policy = policy;
                            }
                            cx.notify();
                        });
                    }),
            ),
        );
    }
    let nothing = matches!(plan.apply, Apply::Update(_) | Apply::Restore)
        && plan.chips.is_empty()
        && plan.conflicts.is_empty();
    body = if nothing {
        body.child(Alert::info(
            "plan-nothing",
            "Nothing to apply. Everything is up to date.",
        ))
    } else {
        let hint = format!("Apply this plan: {}", plan.title);
        let applying = window.applying;
        body.child(h_flex().child(tipped(
            "apply",
            Some(IconName::Check),
            "Apply",
            hint,
            gpui_kit::component::button::ButtonVariant::Primary,
            applying,
            cx.listener(|this, _, _, cx| this.apply_plan(cx)),
        )))
    };
    let clean = window.plan_clean.clone().unwrap_or_default();
    body.child(detail::output("plan-out", &clean))
}
