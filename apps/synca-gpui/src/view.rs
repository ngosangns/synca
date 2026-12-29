//! The window: the inventory pane, the detail column, the rail, the status bar,
//! the dialogs and the messages. Every control is a GPUI Kit part.

use gpui::{
    AnyElement, App, AppContext as _, ClipboardItem, Context, InteractiveElement as _, IntoElement,
    ParentElement as _, PathPromptOptions, Render, SharedString, StatefulInteractiveElement as _,
    Styled as _, Window, div, prelude::FluentBuilder as _, px,
};
use gpui_kit::assets::IconName;
use gpui_kit::component::alert::Alert;
use gpui_kit::component::button::{Button, ButtonVariant, ButtonVariants as _};
use gpui_kit::component::dialog::DialogButtonProps;
use gpui_kit::component::empty::{Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle};
use gpui_kit::component::input::{Input, InputState};
use gpui_kit::component::menu::{ContextMenuExt as _, PopupMenu, PopupMenuItem};
use gpui_kit::component::notification::Notification;
use gpui_kit::component::popover::Popover;
use gpui_kit::component::resizable::{h_resizable, resizable_panel};
use gpui_kit::component::skeleton::Skeleton;
use gpui_kit::component::spinner::Spinner;
use gpui_kit::component::status_bar::StatusBar;
use gpui_kit::component::tab::TabBar;
use gpui_kit::component::table::{TableCell, TableHead, TableHeader, TableRow};
use gpui_kit::component::tooltip::Tooltip;
use gpui_kit::component::{
    ActiveTheme as _, Disableable as _, Icon, Selectable as _, Sizable as _, StyledExt as _,
    WindowExt as _, h_flex, v_flex,
};
use ns_ui::{SIDEBAR_INSET, SIDEBAR_ROW_H, SIDEBAR_SECTION_H, SidebarKey, sidebar_keys};

use crate::*;

/// The rail that holds the Activity and Settings toggles.
const RAIL_W: f32 = 40.;

/// A centered "nothing here" message, Kit's `Empty`.
pub(crate) fn empty(icon: IconName, title: &str, body: Option<&str>) -> Empty {
    let mut header = EmptyHeader::new()
        .media(EmptyMedia::new().child(Icon::new(icon)))
        .title(EmptyTitle::new().child(title.to_string()));
    if let Some(body) = body {
        header = header.description(EmptyDescription::new().child(body.to_string()));
    }
    Empty::new().header(header)
}

/// A spinner and what it is waiting for.
pub(crate) fn working(text: impl Into<SharedString>) -> gpui::Div {
    h_flex()
        .gap_2()
        .p_2()
        .items_center()
        .child(Spinner::new().small())
        .child(div().text_sm().child(text.into()))
}

/// Placeholder rows while a list loads.
pub(crate) fn skeleton_rows(rows: usize) -> gpui::Div {
    v_flex()
        .gap_2()
        .p_2()
        .children((0..rows).map(|_| Skeleton::new().h(px(20.)).w_full()))
}

/// A button that keeps its tooltip while disabled.
pub(crate) fn tipped(
    id: impl Into<SharedString>,
    icon: Option<IconName>,
    label: impl Into<SharedString>,
    tip: impl Into<SharedString>,
    variant: ButtonVariant,
    disabled: bool,
    on_click: impl Fn(&gpui::ClickEvent, &mut Window, &mut App) + 'static,
) -> Button {
    let id: SharedString = id.into();
    Button::new(id)
        .label(label)
        .tooltip(tip)
        .with_variant(variant)
        .small()
        .disabled(disabled)
        .when_some(icon, |button, icon| button.icon(icon))
        .on_click(on_click)
}

/// A tooltip for an element that is not a button.
pub(crate) fn tip(
    text: impl Into<SharedString>,
) -> impl Fn(&mut Window, &mut App) -> gpui::AnyView + 'static {
    let text = text.into();
    move |window, cx| Tooltip::new(text.clone()).build(window, cx)
}

impl SyncaWindow {
    /// The messages a failure left behind. Each stays until it is closed, and
    /// takes its own room above the page instead of covering it. In a short window
    /// the strip scrolls before it takes the list's room.
    pub(crate) fn failure_strip(
        &self,
        window: &Window,
        cx: &mut Context<Self>,
    ) -> Option<AnyElement> {
        if self.failures.is_empty() {
            return None;
        }
        let entity = cx.entity();
        let height = f32::from(window.viewport_size().height);
        Some(
            v_flex()
                .id("failures")
                .flex_shrink_0()
                .w_full()
                .max_h(px((height * 0.16).clamp(64., 160.)))
                .overflow_y_scroll()
                .gap_1()
                .p_1()
                // Newest first: the strip is capped, and what just failed
                // must not be the part that is scrolled away.
                .children(
                    self.failures
                        .iter()
                        .enumerate()
                        .rev()
                        .map(|(index, message)| {
                            let entity = entity.clone();
                            Alert::error(("failure", index), message.clone()).on_close(
                                move |_, _, cx| {
                                    entity.update(cx, |this, cx| {
                                        if index < this.failures.len() {
                                            this.failures.remove(index);
                                            cx.notify();
                                        }
                                    });
                                },
                            )
                        }),
                )
                .into_any_element(),
        )
    }

    /// Opens and closes Kit's dialogs to match the window's state.
    fn sync_dialogs(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        self.focus_switched_tab(window, cx);
        let mut want = Vec::new();
        if self.onboarding.is_some() {
            want.push(Dialog::Install);
        }
        if self.route == Route::Plan && self.plan.is_some() {
            want.push(Dialog::Plan);
        }
        if self.ask.is_some() {
            want.push(Dialog::Ask);
        }
        if want == self.dialogs_shown {
            return;
        }
        // A dialog added on top keeps the ones under it, and their fields.
        let keeps = want.starts_with(&self.dialogs_shown);
        let from = if keeps { self.dialogs_shown.len() } else { 0 };
        self.dialogs_shown = want.clone();
        let entity = cx.entity();
        window.defer(cx, move |window, cx| {
            if !keeps {
                window.close_all_dialogs(cx);
            }
            for &kind in &want[from..] {
                open_dialog(kind, entity.clone(), window, cx);
            }
        });
    }

    /// A tab switch removes the field that had the focus, and Escape is only
    /// heard from inside the dialog. Focus the new tab's first field.
    fn focus_switched_tab(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        let before = std::mem::replace(&mut self.tab_shown, self.onboarding);
        let (Some(before), Some(tab)) = (before, self.onboarding) else {
            return;
        };
        if before == tab {
            return;
        }
        let input = match tab {
            InstallTab::Skill => &self.source_input,
            InstallTab::Mcp => &self.name_input,
            InstallTab::Registry => &self.registry_input,
            InstallTab::McpRegistry => &self.mcp_registry_input,
        }
        .clone();
        window.defer(cx, move |window, cx| {
            input.update(cx, |input, cx| input.focus(window, cx));
        });
    }

    /// Writes waiting for a window, then the success messages.
    fn flush(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        for (field, text) in std::mem::take(&mut self.writes) {
            self.write_input(field, text, window, cx);
        }
        for message in std::mem::take(&mut self.notes) {
            window.defer(cx, move |window, cx| {
                window.push_notification(Notification::success(message), cx);
            });
        }
    }
}

/// The three modal surfaces, in the order they stack.
#[derive(Clone, Copy, PartialEq, Eq, Debug)]
pub(crate) enum Dialog {
    Install,
    Plan,
    Ask,
}

fn open_dialog(kind: Dialog, entity: gpui::Entity<SyncaWindow>, window: &mut Window, cx: &mut App) {
    window.open_dialog(cx, move |dialog, window, cx| {
        let width = f32::from(window.viewport_size().width);
        let closed = entity.clone();
        let dialog = entity.update(cx, |this, cx| match kind {
            Dialog::Install => {
                let tab = this.onboarding.unwrap_or(InstallTab::Skill);
                dialog
                    .title(format!("Install{}", on_machine(this.machine.as_ref())))
                    .w(px((width - 32.).min(640.)))
                    .child(panes::install_dialog(this, tab, window, cx))
            }
            Dialog::Plan => dialog
                .title(format!("Plan{}", on_machine(this.machine.as_ref())))
                .w(px((width - 32.).min(560.)))
                .child(panes::plan_body(this, window, cx)),
            Dialog::Ask => {
                let Some(ask) = this.ask.clone() else {
                    return dialog;
                };
                let cancel = cx.entity();
                let confirm = cx.entity();
                dialog
                    .title(ask.title.clone())
                    .w(px((width - 32.).min(440.)))
                    .child(div().text_sm().child(ask.message.clone()))
                    .footer(
                        h_flex()
                            .w_full()
                            .justify_end()
                            .gap_2()
                            .child(
                                Button::new("ask-cancel")
                                    .label("Cancel")
                                    .outline()
                                    .tooltip("Close without changing anything")
                                    .on_click(move |_, _, cx| {
                                        cancel.update(cx, |this, cx| this.cancel_ask(cx));
                                    }),
                            )
                            .child(
                                Button::new("ask-confirm")
                                    .label(ask.confirm.clone())
                                    .danger()
                                    .tooltip(ask.message.clone())
                                    .on_click(move |_, _, cx| {
                                        confirm.update(cx, |this, cx| this.confirm(cx));
                                    }),
                            ),
                    )
            }
        });
        // Escape, the scrim and the close button all return to the page.
        dialog.on_close(move |_, _, cx| {
            closed.update(cx, |this, cx| {
                this.dialogs_shown.retain(|shown| *shown != kind);
                match kind {
                    Dialog::Install => this.onboarding = None,
                    Dialog::Plan => this.route = Route::List,
                    Dialog::Ask => {
                        this.ask = None;
                        this.pending = None;
                    }
                }
                cx.notify();
            });
        })
    });
}

/// Asks for a folder on the other machine. There is no file dialog for it.
fn ask_remote_folder(this: &SyncaWindow, window: &mut Window, cx: &mut Context<SyncaWindow>) {
    let input = cx.new(|cx| InputState::new(window, cx).placeholder("~/projects/app"));
    let title = format!("Add Workspace{}", on_machine(this.machine.as_ref()));
    let focus = input.clone();
    let entity = cx.entity();
    window.open_alert_dialog(cx, move |dialog, _, _| {
        let (entity, typed) = (entity.clone(), input.clone());
        dialog
            .title(title.clone())
            .description(
                v_flex()
                    .gap_2()
                    .child("The project folder on that machine.")
                    .child(Input::new(&input)),
            )
            .button_props(
                DialogButtonProps::default()
                    .ok_text("Add")
                    .ok_variant(ButtonVariant::Primary)
                    .show_cancel(true),
            )
            .on_ok(move |_, _, cx| {
                let text = typed.read(cx).value().to_string();
                entity.update(cx, |this, cx| this.add_remote_project(text, cx));
                true
            })
    });
    window.defer(cx, move |window, cx| {
        focus.update(cx, |input, cx| input.focus(window, cx));
    });
}

impl Render for SyncaWindow {
    fn render(&mut self, window: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        #[cfg(feature = "devtools")]
        let _clock = perf::clock();
        self.flush(window, cx);
        self.sync_dialogs(window, cx);
        #[cfg(feature = "devtools")]
        self.send_dev_input(window, cx);

        let width = f32::from(window.viewport_size().width);
        let compact = ns_ui::is_compact();
        let detail_shown = !compact || ns_ui::compact_pane() == ns_ui::CompactPane::Detail;
        let room = width - RAIL_W;
        let list_width = if compact {
            room
        } else {
            self.sidebar_width.min(room - ns_ui::MIN_PANE)
        };
        let detail_width = if compact { room } else { room - list_width };

        let body: AnyElement = if compact {
            if detail_shown {
                self.detail_column(detail_width, true, window, cx)
            } else {
                self.inventory_pane(list_width, window, cx)
            }
        } else {
            let list = self.inventory_pane(list_width, window, cx);
            let detail = self.detail_column(detail_width, false, window, cx);
            h_resizable("synca-split")
                .with_state(&self.split)
                .child(
                    resizable_panel()
                        .size(px(list_width))
                        .size_range(px(engine::SIDEBAR_MIN)..px(engine::SIDEBAR_MAX))
                        .child(list),
                )
                .child(resizable_panel().child(detail))
                .into_any_element()
        };
        let scope = self.scope_title();
        let meta = if self.version.is_empty() {
            scope.to_string()
        } else {
            format!("{scope} · {}", self.version)
        };
        let status = status_bar_text(self.busy, &self.status).to_string();
        let status = StatusBar::new()
            .left(
                h_flex()
                    .gap_2()
                    .when(self.busy, |row| row.child(Spinner::new().xsmall()))
                    .child(status),
            )
            .right(meta);
        v_flex()
            .size_full()
            .bg(cx.theme().background)
            .text_color(cx.theme().foreground)
            .font_family(cx.theme().font_family.clone())
            .children(self.failure_strip(window, cx))
            .child(
                h_flex()
                    .flex_1()
                    .min_h_0()
                    .items_stretch()
                    .child(div().flex_1().min_w_0().h_full().child(body))
                    .child(self.rail(cx)),
            )
            .child(status)
    }
}

impl SyncaWindow {
    fn rail(&self, cx: &mut Context<Self>) -> gpui::Div {
        let activity = self.panel == Panel::Activity;
        let settings = self.panel == Panel::Settings;
        v_flex()
            .w(px(RAIL_W))
            .flex_shrink_0()
            .items_center()
            .gap_1()
            .pt_2()
            .border_l_1()
            .border_color(cx.theme().border)
            .child(
                Button::new("rail-activity")
                    .ghost()
                    .icon(IconName::RotateCcwClock)
                    .selected(activity)
                    .tooltip(if activity {
                        "Hide Activity"
                    } else {
                        "Show Activity"
                    })
                    .on_click(cx.listener(|this, _, _, cx| this.toggle_activity(cx))),
            )
            .child(
                Button::new("rail-settings")
                    .ghost()
                    .icon(IconName::Settings)
                    .selected(settings)
                    .tooltip(if settings {
                        "Hide Settings"
                    } else {
                        "Show Settings"
                    })
                    .on_click(cx.listener(|this, _, _, cx| this.toggle_settings(cx))),
            )
    }

    /// The editor column: a title bar over the page the panel and route pick.
    fn detail_column(
        &mut self,
        width: f32,
        compact: bool,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) -> AnyElement {
        let page = main_page(self.panel, self.route);
        let title = match page {
            MainPage::Detail => self
                .selected
                .and_then(|index| self.entries.get(index))
                .map(|entry| entry.title.clone())
                .filter(|title| !title.is_empty())
                .unwrap_or_else(|| self.scope_title().to_string()),
            MainPage::Activity => "Activity".into(),
            MainPage::Settings => "Settings".into(),
            MainPage::Update => "Update".into(),
        };
        let header = h_flex()
            .flex_shrink_0()
            .gap_2()
            .px_3()
            .py_2()
            .border_b_1()
            .border_color(cx.theme().border)
            .when(compact, |row| {
                row.child(
                    Button::new("back-to-list")
                        .small()
                        .ghost()
                        .icon(IconName::ArrowLeft)
                        .tooltip("Back to the list")
                        .on_click(cx.listener(|_, _, _, cx| {
                            ns_ui::show_nav();
                            cx.notify();
                        })),
                )
            })
            .child(div().min_w_0().truncate().font_semibold().child(title));
        let content = width - 24.;
        let page_body: AnyElement = match page {
            // Settings scrolls itself.
            MainPage::Settings => panes::settings_body(self, content, cx),
            _ => {
                let inner = match page {
                    MainPage::Detail => detail::page(self, content, window, cx),
                    MainPage::Activity => panes::activity_body(self, cx),
                    _ => panes::update_body(self, cx),
                };
                div()
                    .id("detail-scroll")
                    .size_full()
                    .overflow_y_scroll()
                    .track_scroll(&self.detail_scroll)
                    .p_3()
                    .child(inner)
                    .into_any_element()
            }
        };
        v_flex()
            .size_full()
            .min_w_0()
            .child(header)
            .child(div().flex_1().min_h_0().child(page_body))
            .when(self.busy && !self.entries.is_empty(), |column| {
                column.child(working(synca_wait(self)))
            })
            .into_any_element()
    }

    /// Scope tabs, the workspace picker, search, the two tables and the
    /// footer commands.
    fn inventory_pane(
        &mut self,
        width: f32,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) -> AnyElement {
        let user = self.scope == Scope::User;
        // The row fill tracks the open skill. Settings, Activity, and Update
        // replace that page, so the rows stay plain. A plan dialog does not.
        let paint = sidebar_paints_entry_focus(
            self.route,
            self.panel != Panel::Closed,
            ns_ui::is_compact(),
            ns_ui::compact_pane() == ns_ui::CompactPane::Detail,
        );
        let list = if self.busy && self.entries.is_empty() {
            v_flex().child(working("Loading…")).child(skeleton_rows(8))
        } else {
            let columns = list_columns(width);
            v_flex()
                .child(self.inventory_group(Kind::Skill, columns, paint, window, cx))
                .child(self.inventory_group(Kind::Mcp, columns, paint, window, cx))
        };
        let scroll = div()
            .id("inventory-scroll")
            .size_full()
            .overflow_y_scroll()
            .track_scroll(&self.list_scroll)
            .child(list);
        v_flex()
            .size_full()
            .bg(cx.theme().sidebar)
            .child(
                div()
                    .flex_shrink_0()
                    .px_2()
                    .pt_2()
                    .child(self.machines.clone()),
            )
            .child(
                div().flex_shrink_0().p_2().child(
                    TabBar::new("scope-tabs")
                        .segmented()
                        .selected_index(if user { 0 } else { 1 })
                        .children(["User", "Workspace"])
                        .on_click({
                            let entity = cx.entity();
                            move |index: &usize, _, cx| {
                                let index = *index;
                                entity.update(cx, |this, cx| {
                                    let scope = if index == 0 {
                                        Scope::User
                                    } else {
                                        Scope::Project
                                    };
                                    this.show_place(scope, this.active_project.clone(), cx);
                                });
                            }
                        }),
                ),
            )
            .when(!user, |pane| pane.child(self.workspace_picker(cx)))
            .child(
                div().flex_shrink_0().px_2().pb_2().child(
                    Input::new(&self.query_input)
                        .prefix(Icon::new(IconName::Search).small())
                        .cleanable(true),
                ),
            )
            .child(
                v_flex()
                    .flex_1()
                    .min_h_0()
                    .on_key_down(cx.listener(|this, event: &gpui::KeyDownEvent, window, cx| {
                        if this.list_focus.is_focused(window) {
                            this.on_list_modified_key(event, cx);
                        }
                    }))
                    .child(sidebar_keys(
                        "synca-sidebar",
                        &self.list_focus,
                        scroll,
                        cx.listener(|this, key: &SidebarKey, _, cx| this.on_list_key(*key, cx)),
                    )),
            )
            .child(commands(
                width >= 400. && f32::from(window.viewport_size().height) < 600.,
                cx,
            ))
            .into_any_element()
    }

    /// The workspace button: a popover that lists the projects, each with its
    /// own remove button, and a button that adds one.
    fn workspace_picker(&self, cx: &mut Context<Self>) -> gpui::Div {
        let current = self
            .active_project
            .as_deref()
            .map(ns_ui::path_name)
            .unwrap_or_else(|| "Select workspace".into());
        let full: SharedString = self
            .active_project
            .as_deref()
            .map(|path| self.shown_path(path))
            .unwrap_or_else(|| "Choose a workspace folder".into())
            .into();
        let entity = cx.entity();
        let picker = Popover::new("workspace-popover")
            .trigger(
                Button::new("workspace-face")
                    .outline()
                    .w_full()
                    .icon(IconName::Folder)
                    .label(current)
                    .tooltip(full)
                    .dropdown_caret(true),
            )
            .content(move |_, _, cx| {
                let popover = cx.entity();
                let (projects, active, here) = {
                    let window = entity.read(cx);
                    (
                        window.projects.clone(),
                        window.active_project.clone(),
                        window.machine.is_none(),
                    )
                };
                let mut panel = v_flex()
                    .id("workspace-panel")
                    .w(px(260.))
                    .max_h(px(280.))
                    .overflow_y_scroll()
                    .gap_1();
                if projects.is_empty() {
                    panel = panel.child(
                        div()
                            .text_xs()
                            .text_color(cx.theme().muted_foreground)
                            .child("No workspaces"),
                    );
                }
                for (index, path) in projects.into_iter().enumerate() {
                    let picked = active.as_ref() == Some(&path);
                    let (name, parent) = workspace_parts(&path);
                    let (select, popover, pick) = (entity.clone(), popover.clone(), path.clone());
                    let (remove, gone) = (entity.clone(), path);
                    panel = panel.child(
                        h_flex()
                            .gap_1()
                            .child(
                                Button::new(("ws", index))
                                    .ghost()
                                    .small()
                                    .flex_1()
                                    .min_w_0()
                                    .justify_start()
                                    .selected(picked)
                                    .icon(IconName::Folder)
                                    .label(if parent.is_empty() {
                                        name.clone()
                                    } else {
                                        let parent = if here {
                                            ns_ui::display_path(&parent)
                                        } else {
                                            parent
                                        };
                                        format!("{name} · {parent}")
                                    })
                                    .on_click(move |_, window, cx| {
                                        select.update(cx, |this, cx| {
                                            engine::save_projects(
                                                this.machine.as_ref(),
                                                &this.projects,
                                                Some(&pick),
                                            );
                                            this.show_place(this.scope, Some(pick.clone()), cx);
                                        });
                                        popover.update(cx, |state, cx| state.dismiss(window, cx));
                                    }),
                            )
                            .child(
                                Button::new(("ws-rm", index))
                                    .ghost()
                                    .small()
                                    .icon(IconName::Trash)
                                    .tooltip("Remove")
                                    .on_click(move |_, _, cx| {
                                        remove.update(cx, |this, cx| this.drop_project(&gone, cx));
                                    }),
                            ),
                    );
                }
                panel
            });
        h_flex()
            .flex_shrink_0()
            .px_2()
            .pb_2()
            .gap_1()
            .child(div().flex_1().min_w_0().child(picker))
            .child(
                Button::new("add-workspace")
                    .outline()
                    .icon(IconName::FolderPlus)
                    .tooltip("Add a workspace folder")
                    .on_click(cx.listener(|this, _, window, cx| {
                        if this.machine.is_some() {
                            ask_remote_folder(this, window, cx);
                            return;
                        }
                        let picked = cx.prompt_for_paths(PathPromptOptions {
                            files: false,
                            directories: true,
                            multiple: false,
                            prompt: Some("Add Workspace".into()),
                        });
                        cx.spawn(async move |this, cx| {
                            let Ok(Ok(Some(paths))) = picked.await else {
                                return;
                            };
                            this.update(cx, |this, cx| {
                                if let Some(path) = paths.first() {
                                    this.add_project(path.display().to_string(), cx);
                                }
                            })
                            .ok();
                        })
                        .detach();
                    })),
            )
    }

    /// One table: a heading with the count and token total, sortable column
    /// heads, and the rows near the viewport.
    fn inventory_group(
        &self,
        kind: Kind,
        columns: ListColumns,
        paint: bool,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) -> gpui::Div {
        let cache = &self.inventory;
        let (title, none, rows, note, total_tokens, sort) = match kind {
            Kind::Skill => (
                "Skills",
                "No skills",
                &cache.skills,
                &cache.skills_note,
                cache.skills_tokens,
                cache.skill_sort,
            ),
            Kind::Mcp => (
                "MCP",
                "No MCP servers",
                &cache.mcps,
                &cache.mcps_note,
                cache.mcps_tokens,
                cache.mcp_sort,
            ),
        };
        let total = match total_tokens {
            Some(tokens) => format!("{} · {}", rows.len(), engine::format_tokens(tokens)),
            None => rows.len().to_string(),
        };
        let heading_tip = match total_tokens {
            Some(_) if kind == Kind::Mcp => format!(
                "{title}: {total} tokens (probed where available, config estimates otherwise)"
            ),
            Some(_) => format!("{title}: {total} estimated tokens"),
            None => format!("{title}: {} shown", rows.len()),
        };
        let mut group = v_flex().w_full().child(
            h_flex()
                .id(SharedString::from(format!("heading-{title}")))
                .h(px(SIDEBAR_SECTION_H))
                .flex_shrink_0()
                .px_3()
                .gap_2()
                .text_xs()
                .text_color(cx.theme().muted_foreground)
                .tooltip(tip(heading_tip))
                .child(div().flex_1().min_w_0().font_semibold().child(title))
                .children(note.as_ref().map(|text| {
                    div()
                        .flex_none()
                        .text_color(cx.theme().warning)
                        .child(text.clone())
                }))
                .child(div().flex_none().child(total)),
        );
        if rows.is_empty() {
            let text = if self.query.trim().is_empty() {
                none.to_string()
            } else {
                format!("No {} match “{}”", title.to_lowercase(), self.query.trim())
            };
            return group.child(
                div()
                    .h(px(SIDEBAR_ROW_H))
                    .px_3()
                    .text_sm()
                    .text_color(cx.theme().muted_foreground)
                    .truncate()
                    .child(text),
            );
        }
        group = group.child(table_head(kind, sort, columns, cx));
        let top = match kind {
            Kind::Skill => rows_origin(&[], rows.len()),
            Kind::Mcp => rows_origin(&[cache.skills.len()], rows.len()),
        };
        let view = f32::from(self.list_scroll.bounds().size.height);
        let seen = -f32::from(self.list_scroll.offset().y);
        let std::ops::Range { start, end } = rows_in_view(rows.len(), top, view, seen);
        if start > 0 {
            group = group.child(list_spacer(start));
        }
        let focused = paint && self.list_focus.is_focused(window);
        for &index in &rows[start..end] {
            group = group.child(self.inventory_row(index, kind, columns, paint, focused, cx));
        }
        if end < rows.len() {
            group = group.child(list_spacer(rows.len() - end));
        }
        group
    }

    fn inventory_row(
        &self,
        index: usize,
        kind: Kind,
        columns: ListColumns,
        paint: bool,
        focused: bool,
        cx: &mut Context<Self>,
    ) -> AnyElement {
        let cache = &self.inventory;
        let primary = paint && self.selected == Some(index);
        let chosen = paint && self.bulk.contains(&index);
        let (sync, tokens) = cache.counts[index].clone();
        let broken = self.entries[index].probe_error.clone();
        let theme = cx.theme();
        let mut row = TableRow::new()
            .h(px(SIDEBAR_ROW_H))
            .items_center()
            .px(px(SIDEBAR_INSET))
            .when(chosen, |row| row.bg(theme.list_active))
            .when(focused && primary, |row| {
                row.border_1().border_color(theme.list_active_border)
            })
            .text_sm()
            .child(
                cell(Some(ICON_W)).child(match (kind, broken.is_some()) {
                    (_, true) => Icon::new(IconName::TriangleAlert)
                        .small()
                        .text_color(theme.danger),
                    (Kind::Skill, _) => Icon::new(IconName::BookOpen).small(),
                    (Kind::Mcp, _) => Icon::new(IconName::Plug).small(),
                }),
            )
            .child(cell(None).child(div().truncate().child(cache.titles[index].clone())));
        if columns.origin {
            row = row.child(
                cell(Some(COL_ORIGIN_W)).children(cache.origin[index].as_ref().map(
                    |(origin, _)| {
                        let remote = *origin == engine::Origin::Remote;
                        div()
                            .text_color(if remote {
                                theme.link
                            } else {
                                theme.muted_foreground
                            })
                            .child(origin.label())
                    },
                )),
            );
        }
        row = row
            .child(cell(Some(COL_DOT_W)).when(cache.mismatch[index], |cell| {
                cell.child(div().size(px(COL_DOT_W)).rounded_full().bg(theme.warning))
            }))
            .child(cell(Some(COL_SYNC_W)).text_right().child(sync));
        if columns.tokens {
            row = row.child(cell(Some(COL_TOKEN_W)).text_right().child(tokens));
        }
        let hover = theme.list_hover;
        // The tooltip says what the row's cells abbreviate.
        let mut lines = format!("{}\n{}", cache.titles[index], cache.meta[index]);
        if let Some(error) = &broken {
            lines.push_str("\nProbe failed: ");
            lines.push_str(error);
        }
        if let Some((_, origin)) = &cache.origin[index] {
            lines.push('\n');
            lines.push_str(origin);
        }
        let entity = cx.entity();
        div()
            .id(cache.ids[index].clone())
            .w_full()
            .cursor_pointer()
            .when(!chosen, |row| row.hover(|style| style.bg(hover)))
            .tooltip(tip(lines))
            .on_click(
                cx.listener(move |this, event: &gpui::ClickEvent, window, cx| {
                    this.list_focus.focus(window, cx);
                    this.click_row(index, event.modifiers(), cx);
                }),
            )
            .on_mouse_down(
                gpui::MouseButton::Right,
                cx.listener(move |this, _: &gpui::MouseDownEvent, _, cx| {
                    this.right_click_row(index, cx);
                }),
            )
            .context_menu(move |menu, _, cx| row_menu(menu, index, &entity, cx))
            .child(row)
            .into_any_element()
    }
}

/// One table cell of a fixed width, or the one that takes the rest.
fn cell(width: Option<f32>) -> TableCell {
    let cell = TableCell::new().px_0().py_0().min_w_0();
    match width {
        Some(width) => cell.flex_none().w(px(width)),
        None => cell.flex_1(),
    }
}

/// The column heads. A click sorts ascending, then descending, then off, for
/// this table only.
fn table_head(
    kind: Kind,
    sort: ListSort,
    columns: ListColumns,
    cx: &mut Context<SyncaWindow>,
) -> gpui::Div {
    let head = |column: SortColumn, width: Option<f32>, cx: &mut Context<SyncaWindow>| {
        let prefix = if kind == Kind::Skill { "skills" } else { "mcp" };
        let name = sort_name(column);
        let button = Button::new(SharedString::from(format!(
            "sort-{prefix}-{}",
            name.to_lowercase()
        )))
        .ghost()
        .xsmall()
        .compact()
        .label(name)
        .tooltip(sort_tip(column, sort, kind))
        .selected(sort.column == column)
        .when(sort.column == column, |button| {
            button.icon(if sort.ascending {
                IconName::ArrowUp
            } else {
                IconName::ArrowDown
            })
        })
        .on_click(cx.listener(move |this, _, _, cx| this.set_sort(kind, column, cx)));
        let cell = TableHead::new().px_0().py_0().min_w_0().child(button);
        match width {
            Some(width) => cell.flex_none().w(px(width)),
            None => cell.flex_1(),
        }
    };
    let spacer = |width: f32| {
        TableHead::new()
            .px_0()
            .py_0()
            .min_w_0()
            .flex_none()
            .w(px(width))
    };
    let mut row = TableRow::new()
        .items_center()
        .px(px(SIDEBAR_INSET))
        .child(spacer(ICON_W))
        .child(head(SortColumn::Name, None, cx));
    if columns.origin {
        row = row.child(head(SortColumn::Origin, Some(COL_ORIGIN_W), cx));
    }
    row = row
        .child(spacer(COL_DOT_W))
        .child(head(SortColumn::Sync, Some(COL_SYNC_W), cx));
    if columns.tokens {
        row = row.child(head(SortColumn::Tokens, Some(COL_TOKEN_W), cx));
    }
    div()
        .flex_shrink_0()
        .w_full()
        .h(px(TABLE_HEAD_H))
        .child(TableHeader::new().child(row))
}

/// What a row menu item does to the window.
type MenuRun = Box<dyn Fn(&mut SyncaWindow, &mut Context<SyncaWindow>)>;

/// The right-click menu for one row. When the row sits inside the bulk
/// selection, the items act on every selected entry of the row's kind; alone,
/// they act on the row.
fn row_menu(
    menu: PopupMenu,
    index: usize,
    entity: &gpui::Entity<SyncaWindow>,
    cx: &App,
) -> PopupMenu {
    let window = entity.read(cx);
    let here = window.machine.is_none();
    let Some(entry) = window.entries.get(index) else {
        return menu;
    };
    let kind = entry.kind;
    let keys = if window.bulk.contains(&index) {
        keys_for_kind(&window.entries, &window.bulk, kind)
    } else {
        vec![entry.key.clone()]
    };
    let update_keys = updatable_keys(&window.entries, &keys, kind);
    let path = entry.paths.first().cloned();
    let count = keys.len();
    let one = count == 1;
    let target = if kind == Kind::Skill {
        Target::Skills
    } else {
        Target::Mcp
    };
    let item = |label: String, icon: IconName, run: MenuRun| {
        let entity = entity.clone();
        PopupMenuItem::new(label)
            .icon(icon)
            .on_click(move |_, _, cx| entity.update(cx, |this, cx| run(this, cx)))
    };
    let sync_keys = keys.clone();
    let mut menu = menu
        .item(item(
            "Show detail".into(),
            IconName::Eye,
            Box::new(move |this, cx| this.show_row(index, cx)),
        ))
        .item(item(
            if one {
                "Sync this".into()
            } else {
                format!("Sync {count} selected…")
            },
            IconName::Repeat,
            Box::new(move |this, cx| {
                if one {
                    this.plan_sync(target, Some(sync_keys[0].clone()), cx);
                } else {
                    this.ask_sync_many(target, sync_keys.clone(), cx);
                }
            }),
        ));
    if !update_keys.is_empty() {
        let label = if update_keys.len() == 1 {
            "Update".to_string()
        } else if kind == Kind::Skill {
            format!("Update {} skills…", update_keys.len())
        } else {
            format!("Update {} MCPs…", update_keys.len())
        };
        menu = menu.item(item(
            label,
            IconName::RefreshCw,
            Box::new(move |this, cx| {
                if kind == Kind::Skill {
                    this.plan_updates(update_keys.clone(), cx);
                } else {
                    this.plan_mcp_updates(update_keys.clone(), cx);
                }
            }),
        ));
    }
    menu = menu.separator();
    if kind != Kind::Skill {
        let probe_keys = keys.clone();
        menu = menu.item(item(
            if one {
                "Probe tokens".into()
            } else {
                format!("Probe {count} MCPs…")
            },
            IconName::Gauge,
            Box::new(move |this, cx| this.probe_mcp(probe_keys.clone(), true, cx)),
        ));
    }
    let remove_keys = keys.clone();
    let copy_keys = keys.join("\n");
    menu = menu
        .item(item(
            if one {
                "Remove…".into()
            } else if kind == Kind::Skill {
                format!("Remove {count} skills…")
            } else {
                format!("Remove {count} MCPs…")
            },
            IconName::Trash,
            Box::new(move |this, cx| this.ask_remove(remove_keys.clone(), kind, cx)),
        ))
        .item(
            PopupMenuItem::new(if one { "Copy key" } else { "Copy keys" })
                .icon(IconName::Copy)
                .on_click(move |_, _, cx| {
                    cx.write_to_clipboard(ClipboardItem::new_string(copy_keys.clone()));
                }),
        );
    if let Some(path) = path {
        let (copy, reveal) = (path.clone(), path);
        menu = menu
            .separator()
            .item(
                PopupMenuItem::new("Copy path")
                    .icon(IconName::Copy)
                    .on_click(move |_, _, cx| {
                        cx.write_to_clipboard(ClipboardItem::new_string(copy.clone()));
                    }),
            )
            .when(here, |menu| {
                menu.item(
                    PopupMenuItem::new("Reveal in Finder")
                        .icon(IconName::FolderOpen)
                        .on_click(move |_, _, _| ns_ui::reveal(&reveal)),
                )
            });
    }
    menu
}

/// The footer commands, one full-width button each, so every name stays whole.
/// `beside` puts Maintenance next to the rest, for a short window with the width.
fn commands(beside: bool, cx: &mut Context<SyncaWindow>) -> gpui::Div {
    let main = v_flex()
        .child(command(
            "install",
            IconName::Download,
            "Install…",
            "Install a skill, add an MCP server, or search skills.sh (⌘1 Skill · ⌘2 MCP · ⌘3 Registry)",
            true,
            cx.listener(|this, _, _, cx| this.open_install(InstallTab::Skill, cx)),
        ))
        .child(command(
            "reload",
            IconName::RefreshCw,
            "Reload",
            "Reload the inventory",
            false,
            cx.listener(|this, _, _, cx| this.reload(cx)),
        ))
        .child(command(
            "sync-all",
            IconName::Repeat,
            "Sync all",
            "Confirm, then sync every skill and MCP server to the enabled agents",
            false,
            cx.listener(|this, _, _, cx| this.ask_sync_all(cx)),
        ));
    let maintenance = v_flex()
        .child(command_caption("Maintenance", cx))
        .child(command(
            "check-updates",
            IconName::Search,
            "Check skill updates",
            "Check skills installed from skills.sh for newer versions (preview first)",
            false,
            cx.listener(|this, _, _, cx| this.plan_updates(Vec::new(), cx)),
        ))
        .child(command(
            "check-mcp-updates",
            IconName::Search,
            "Check MCP updates",
            "Check MCP servers installed from the registry for newer versions (preview first)",
            false,
            cx.listener(|this, _, _, cx| this.plan_mcp_updates(Vec::new(), cx)),
        ))
        .child(command(
            "restore-lock",
            IconName::RotateCcw,
            "Restore from lock",
            "Reinstall the skills the lock file records (preview first)",
            false,
            cx.listener(|this, _, _, cx| this.plan_restore(cx)),
        ));
    let column = |group: gpui::Div| {
        if beside {
            group.flex_1().min_w_0()
        } else {
            group.w_full()
        }
    };
    div()
        .flex()
        .when(!beside, |footer| footer.flex_col())
        .flex_shrink_0()
        .w_full()
        .p_1()
        .border_t_1()
        .border_color(cx.theme().border)
        .child(column(main))
        .child(column(maintenance))
}

fn command_caption(text: &'static str, cx: &App) -> gpui::Div {
    div()
        .px_2()
        .pt_1()
        .text_xs()
        .font_semibold()
        .text_color(cx.theme().muted_foreground)
        .child(text)
}

pub(crate) fn command(
    id: &'static str,
    icon: IconName,
    label: &'static str,
    tooltip: &'static str,
    emphasize: bool,
    on_click: impl Fn(&gpui::ClickEvent, &mut Window, &mut App) + 'static,
) -> Button {
    let button = Button::new(id)
        .w_full()
        .justify_start()
        .small()
        .accessibility_label(label)
        .child(
            h_flex()
                .w_full()
                .gap_2()
                .child(Icon::new(icon).small())
                .child(label),
        )
        .tooltip(tooltip)
        .on_click(on_click);
    if emphasize {
        button.primary()
    } else {
        button.ghost()
    }
}

/// Keeps the place of the rows a frame did not build.
fn list_spacer(rows: usize) -> gpui::Div {
    div()
        .w_full()
        .flex_shrink_0()
        .h(px(rows as f32 * SIDEBAR_ROW_H))
}
