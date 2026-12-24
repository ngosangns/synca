//! The one screen both registry tabs share: a search box, view buttons, a
//! virtual list of results and its empty, loading and failure states.

use std::ops::Range;

use gpui::{
    AnyElement, App, Context, InteractiveElement as _, IntoElement, ParentElement as _,
    SharedString, StatefulInteractiveElement as _, Styled as _, UniformListScrollHandle, Window,
    div, prelude::FluentBuilder as _, px, uniform_list,
};
use gpui_kit::assets::IconName;
use gpui_kit::component::alert::Alert;
use gpui_kit::component::button::{Button, ButtonVariant};
use gpui_kit::component::list::ListItem;
use gpui_kit::component::{ActiveTheme as _, Sizable as _, h_flex, v_flex};

use crate::SyncaWindow;
use crate::view::{empty, skeleton_rows, tip, tipped, working};

/// One result row, and the list area that scrolls them.
pub(crate) const ROW_H: f32 = 48.;
pub(crate) const LIST_H: f32 = 260.;

/// The view switch: the current view is the filled button.
pub(crate) fn views(
    buttons: Vec<(String, &'static str, &'static str, bool)>,
    cx: &mut Context<SyncaWindow>,
    pick: fn(&mut SyncaWindow, usize, &mut Context<SyncaWindow>),
) -> gpui::Div {
    h_flex()
        .flex_wrap()
        .gap_1()
        .children(
            buttons
                .into_iter()
                .enumerate()
                .map(|(index, (id, label, hint, current))| {
                    tipped(
                        id,
                        None,
                        label,
                        hint,
                        if current {
                            ButtonVariant::Primary
                        } else {
                            ButtonVariant::Secondary
                        },
                        false,
                        cx.listener(move |this, _, _, cx| pick(this, index, cx)),
                    )
                }),
        )
}

/// The fixed area the states and the list take, so the dialog does not jump.
pub(crate) fn frame(child: impl IntoElement) -> AnyElement {
    div()
        .w_full()
        .h(px(LIST_H))
        .overflow_hidden()
        .child(child)
        .into_any_element()
}

pub(crate) fn loading(text: &'static str) -> AnyElement {
    frame(v_flex().child(working(text)).child(skeleton_rows(5)))
}

pub(crate) fn nothing(icon: IconName, title: &str, body: &str) -> AnyElement {
    frame(empty(icon, title, Some(body)))
}

/// The failure message, its hint under it, and a way to try again.
pub(crate) fn failure(
    id: &'static str,
    message: &str,
    hint_text: &'static str,
    retry: impl Fn(&gpui::ClickEvent, &mut Window, &mut App) + 'static,
    cx: &App,
) -> AnyElement {
    let (head, hint) = match message.split_once("\nhint: ") {
        Some((head, hint)) => (head.to_string(), Some(hint.to_string())),
        None => (message.to_string(), None),
    };
    frame(
        v_flex()
            .id(id)
            .size_full()
            .overflow_y_scroll()
            .gap_2()
            .child(Alert::warning(
                SharedString::from(format!("{id}-message")),
                head,
            ))
            .children(hint.map(|hint| {
                div()
                    .text_xs()
                    .text_color(cx.theme().muted_foreground)
                    .child(hint)
            }))
            .child(
                h_flex().child(
                    Button::new(id)
                        .small()
                        .outline()
                        .icon(IconName::RefreshCw)
                        .label("Try again")
                        .tooltip(hint_text)
                        .on_click(retry),
                ),
            ),
    )
}

/// A two-line result with tags at its end.
#[allow(clippy::too_many_arguments)]
pub(crate) fn row(
    id: (&'static str, usize),
    selected: bool,
    title: String,
    subtitle: String,
    hint: String,
    suffix: Vec<AnyElement>,
    on_click: impl Fn(&gpui::ClickEvent, &mut Window, &mut App) + 'static,
    cx: &App,
) -> ListItem {
    ListItem::new(id)
        .w_full()
        .h(px(ROW_H))
        .selected(selected)
        .on_click(on_click)
        .child(
            h_flex()
                .id((id.0, id.1 + 1_000_000))
                .w_full()
                .gap_2()
                .tooltip(tip(hint))
                .child(
                    v_flex()
                        .flex_1()
                        .min_w_0()
                        .child(div().truncate().text_sm().child(title))
                        .when(!subtitle.is_empty(), |column| {
                            column.child(
                                div()
                                    .truncate()
                                    .text_xs()
                                    .text_color(cx.theme().muted_foreground)
                                    .child(subtitle),
                            )
                        }),
                )
                .children(suffix),
        )
}

/// The summary over a virtual list of `count` rows, with a last row that
/// loads the next page when there is one.
#[allow(clippy::too_many_arguments)]
pub(crate) fn results(
    id: &'static str,
    summary: &str,
    count: usize,
    more: Option<(bool, &'static str)>,
    scroll: &UniformListScrollHandle,
    cx: &mut Context<SyncaWindow>,
    render: fn(&mut SyncaWindow, usize, &mut Context<SyncaWindow>) -> AnyElement,
    load_more: fn(&mut SyncaWindow, &mut Context<SyncaWindow>),
) -> AnyElement {
    let total = count + usize::from(more.is_some());
    let keep = scroll.0.borrow().base_handle.clone();
    let list = uniform_list(
        id,
        total,
        cx.processor(move |this, range: Range<usize>, _, cx| {
            range
                .map(|index| {
                    if index < count {
                        return render(this, index, cx);
                    }
                    let (busy, hint) = more.unwrap_or((false, ""));
                    h_flex()
                        .h(px(ROW_H))
                        .w_full()
                        .justify_center()
                        .child(tipped(
                            format!("{id}-more"),
                            Some(IconName::Download),
                            if busy { "Loading…" } else { "Load more" },
                            hint,
                            ButtonVariant::Secondary,
                            busy,
                            cx.listener(move |this, _, _, cx| load_more(this, cx)),
                        ))
                        .into_any_element()
                })
                .collect::<Vec<_>>()
        }),
    )
    .track_scroll(scroll)
    .h_full();
    v_flex()
        .gap_1()
        .child(
            div()
                .text_xs()
                .text_color(cx.theme().muted_foreground)
                .child(summary.to_string()),
        )
        .child(
            div()
                .id(SharedString::from(format!("{id}-frame")))
                .w_full()
                .h(px(LIST_H))
                .rounded(cx.theme().radius)
                .border_1()
                .border_color(cx.theme().border)
                .on_scroll(move |event, window, cx| crate::contain_scroll(&keep, event, window, cx))
                .child(list),
        )
        .into_any_element()
}
