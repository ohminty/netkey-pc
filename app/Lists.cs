using System;
using System.Text.Json.Nodes;
using Microsoft.UI.Text;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Documents;
using Microsoft.UI.Xaml.Media;

namespace NetKey;

/// <summary>The list rows (players, chat messages, public parties), built in code.</summary>
public sealed partial class MainWindow
{
    private static TextBlock Caption(string text, string brush = "TextFillColorSecondaryBrush") => new()
    {
        Text = text,
        Style = (Style)Application.Current.Resources["CaptionTextBlockStyle"],
        Foreground = Res(brush),
        TextWrapping = TextWrapping.Wrap,
    };

    private static Border Badge(string text) => new()
    {
        CornerRadius = new CornerRadius(4),
        Padding = new Thickness(7, 1, 7, 1),
        VerticalAlignment = VerticalAlignment.Center,
        Background = Res("SubtleFillColorSecondaryBrush"),
        Child = new TextBlock { Text = text, Style = (Style)Application.Current.Resources["CaptionTextBlockStyle"] },
    };

    private static UIElement MemberRow(MemberItem m)
    {
        var g = new Grid { ColumnSpacing = 12, Padding = new Thickness(0, 6, 0, 6) };
        g.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        g.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        g.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        g.Children.Add(new PersonPicture { DisplayName = m.Name, Width = 32, Height = 32 });
        var name = new TextBlock { Text = m.Name, VerticalAlignment = VerticalAlignment.Center, TextTrimming = TextTrimming.CharacterEllipsis };
        Grid.SetColumn(name, 1);
        g.Children.Add(name);
        if (m.Tag != "")
        {
            var b = Badge(m.Tag);
            Grid.SetColumn(b, 2);
            g.Children.Add(b);
        }
        return g;
    }

    private UIElement ChatRow(ChatItem c)
    {
        var head = new StackPanel { Orientation = Orientation.Horizontal, Spacing = 8 };
        head.Children.Add(new TextBlock
        {
            Text = c.Nick,
            FontWeight = FontWeights.SemiBold,
            Foreground = Res(c.IsHost ? "AccentTextFillColorPrimaryBrush" : "TextFillColorPrimaryBrush"),
        });
        if (c.Badge != "") head.Children.Add(Badge(c.Badge));
        var time = Caption(c.Time, "TextFillColorTertiaryBrush");
        time.VerticalAlignment = VerticalAlignment.Center;
        head.Children.Add(time);
        var row = new StackPanel { Spacing = 2, Padding = new Thickness(18, 6, 18, 6), Tag = c.Id, Background = new SolidColorBrush(Microsoft.UI.Colors.Transparent) };
        row.Children.Add(head);
        row.Children.Add(new TextBlock { Text = c.Text, TextWrapping = TextWrapping.Wrap, IsTextSelectionEnabled = true });

        var menu = new MenuFlyout();
        var copy = new MenuFlyoutItem { Text = "Copy text", Icon = new FontIcon { Glyph = "" } };
        copy.Click += (_, _) => Copy(c.Text);
        menu.Items.Add(copy);
        if (_isHost && !c.IsMe)
        {
            var del = new MenuFlyoutItem { Text = "Delete message", Icon = new FontIcon { Glyph = "\uE74D" } };
            del.Click += async (_, _) => await HostAction("chat_delete", new() { ["id"] = c.Id });
            menu.Items.Add(del);
            var mute = new MenuFlyoutItem { Text = c.Muted ? "Unmute sender" : "Mute sender in this chat", Icon = new FontIcon { Glyph = "\uE74F" } };
            mute.Click += async (_, _) =>
            {
                await HostAction("chat_mute", new() { ["id"] = c.Id, ["on"] = !c.Muted });
                c.Muted = !c.Muted;
            };
            menu.Items.Add(mute);
        }
        if (!c.IsMe)
        {
            var report = new MenuFlyoutItem { Text = "Report message…", Icon = new FontIcon { Glyph = "" } };
            report.Click += (_, _) => ReportMessage(c);
            menu.Items.Add(report);
        }
        row.ContextFlyout = menu;
        return row;
    }

    /// <summary>A player in the party this PC hosts: online dot, ping, and Remove.</summary>
    private UIElement HostMemberRow(JsonNode m)
    {
        var g = new Grid { ColumnSpacing = 12, Padding = new Thickness(0, 6, 0, 6) };
        g.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        g.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        g.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        g.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        var name = m.Str("name");
        g.Children.Add(new PersonPicture { DisplayName = name, Width = 32, Height = 32 });
        var info = new StackPanel { VerticalAlignment = VerticalAlignment.Center };
        info.Children.Add(new TextBlock { Text = name, TextTrimming = TextTrimming.CharacterEllipsis });
        if (m.Str("warning") is { Length: > 0 } w) info.Children.Add(Caption(w, "SystemFillColorCautionBrush"));
        Grid.SetColumn(info, 1);
        g.Children.Add(info);
        var online = m.Bool("online");
        var state = new StackPanel { Orientation = Orientation.Horizontal, Spacing = 6, VerticalAlignment = VerticalAlignment.Center };
        state.Children.Add(new Microsoft.UI.Xaml.Shapes.Ellipse
        {
            Width = 8, Height = 8, VerticalAlignment = VerticalAlignment.Center,
            Fill = Res(online ? "SystemFillColorSuccessBrush" : "SystemFillColorCautionBrush"),
        });
        var rtt = m.Num("rtt_ms");
        state.Children.Add(new TextBlock
        {
            Text = online ? (rtt > 0 ? $"{rtt:0} ms" : "Online") : "Connecting…",
            Foreground = Res("TextFillColorSecondaryBrush"),
        });
        Grid.SetColumn(state, 2);
        g.Children.Add(state);
        var remove = new Button { Content = "Remove", VerticalAlignment = VerticalAlignment.Center };
        var id = (int)m.Num("id");
        remove.Click += async (_, _) =>
        {
            var dlg = new ContentDialog
            {
                XamlRoot = Content.XamlRoot,
                Title = $"Remove {name}?",
                Content = "They're disconnected from the party and can't join it again. (A new party with a new code lets them back in.)",
                PrimaryButtonText = "Remove",
                CloseButtonText = "Cancel",
                DefaultButton = ContentDialogButton.Close,
            };
            if (await dlg.ShowAsync() == ContentDialogResult.Primary)
                await HostAction("host_kick", new() { ["id"] = id });
        };
        Grid.SetColumn(remove, 3);
        g.Children.Add(remove);
        return g;
    }

    /// <summary>A join request: name, key check, Let in / Turn down.</summary>
    private UIElement RequestRow(JsonNode p)
    {
        var g = new Grid { ColumnSpacing = 12, Padding = new Thickness(0, 8, 0, 8) };
        g.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        g.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        g.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        var name = p.Str("name");
        g.Children.Add(new PersonPicture { DisplayName = name, Width = 36, Height = 36 });
        var info = new StackPanel { VerticalAlignment = VerticalAlignment.Center, Spacing = 2 };
        info.Children.Add(new TextBlock { Text = name, FontWeight = FontWeights.SemiBold, TextTrimming = TextTrimming.CharacterEllipsis });
        var check = new TextBlock { Foreground = Res("TextFillColorSecondaryBrush") };
        check.Inlines.Add(new Run { Text = "Key check " });
        check.Inlines.Add(new Run { Text = p.Str("key_check"), FontFamily = new FontFamily("Cascadia Mono, Consolas") });
        info.Children.Add(check);
        Grid.SetColumn(info, 1);
        g.Children.Add(info);
        var buttons = new StackPanel { Orientation = Orientation.Horizontal, Spacing = 8, VerticalAlignment = VerticalAlignment.Center };
        var pub = p.Str("pub");
        var yes = new Button { Content = "Let in", Style = (Style)Application.Current.Resources["AccentButtonStyle"], MinWidth = 90 };
        var no = new Button { Content = "Turn down" };
        yes.Click += async (_, _) => { yes.IsEnabled = no.IsEnabled = false; await HostAction("host_approve", new() { ["pub"] = pub }); };
        no.Click += async (_, _) => { yes.IsEnabled = no.IsEnabled = false; await HostAction("host_reject", new() { ["pub"] = pub }); };
        buttons.Children.Add(yes);
        buttons.Children.Add(no);
        Grid.SetColumn(buttons, 2);
        g.Children.Add(buttons);
        return g;
    }

    private UIElement ListingCard(ListingItem l)
    {
        var info = new StackPanel { Spacing = 4 };
        info.Children.Add(new TextBlock
        {
            Text = l.Title,
            Style = (Style)Application.Current.Resources["SubtitleTextBlockStyle"],
            TextTrimming = TextTrimming.CharacterEllipsis,
        });
        var line = new TextBlock { TextWrapping = TextWrapping.Wrap, Foreground = Res("TextFillColorSecondaryBrush") };
        line.Inlines.Add(new Run { Text = "Hosted by " });
        line.Inlines.Add(new Run { Text = l.Host, FontWeight = FontWeights.SemiBold });
        line.Inlines.Add(new Run { Text = $"  ·  {l.Players}  ·  {l.Ping}" });
        info.Children.Add(line);
        if (l.Games != "")
            info.Children.Add(new TextBlock { Text = l.Games, TextWrapping = TextWrapping.Wrap, Foreground = Res("AccentTextFillColorPrimaryBrush") });
        if (l.Description != "")
            info.Children.Add(new TextBlock
            {
                Text = l.Description, TextWrapping = TextWrapping.Wrap, MaxLines = 3,
                TextTrimming = TextTrimming.CharacterEllipsis, Margin = new Thickness(0, 4, 0, 0),
            });
        if (l.Extra != "") info.Children.Add(Caption(l.Extra, "TextFillColorTertiaryBrush"));

        var join = new Button
        {
            Content = l.JoinLabel, MinWidth = 110, VerticalAlignment = VerticalAlignment.Center, IsEnabled = l.CanJoin,
            Style = (Style)Application.Current.Resources["AccentButtonStyle"],
        };
        join.Click += async (_, _) => await JoinListing(join, l.Id);

        var g = new Grid { ColumnSpacing = 16 };
        g.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        g.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        g.Children.Add(info);
        Grid.SetColumn(join, 1);
        g.Children.Add(join);
        return new Border { Style = (Style)Application.Current.Resources["Card"], Child = g };
    }

    private static UIElement UpcomingCard(ListingItem l)
    {
        var g = new Grid { ColumnSpacing = 16 };
        g.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        g.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        g.Children.Add(new FontIcon { Glyph = "", FontSize = 18, VerticalAlignment = VerticalAlignment.Center, Foreground = Res("TextFillColorSecondaryBrush") });
        var info = new StackPanel { Spacing = 2 };
        info.Children.Add(new TextBlock { Text = l.Title, FontWeight = FontWeights.SemiBold, TextTrimming = TextTrimming.CharacterEllipsis });
        info.Children.Add(new TextBlock
        {
            Text = $"{l.When}  ·  hosted by {l.Host}" + (l.Games != "" ? $"  ·  {l.Games}" : ""),
            TextWrapping = TextWrapping.Wrap, Foreground = Res("TextFillColorSecondaryBrush"),
        });
        Grid.SetColumn(info, 1);
        g.Children.Add(info);
        return new Border { Style = (Style)Application.Current.Resources["Card"], Padding = new Thickness(16, 12, 16, 12), Child = g };
    }
}
