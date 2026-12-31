package app.pult;

import android.app.Activity;
import android.app.AlertDialog;
import android.app.DownloadManager;
import android.content.ActivityNotFoundException;
import android.content.Intent;
import android.content.SharedPreferences;
import android.graphics.Color;
import android.graphics.Insets;
import android.graphics.Typeface;
import android.graphics.drawable.GradientDrawable;
import android.graphics.drawable.RippleDrawable;
import android.content.res.ColorStateList;
import android.net.Uri;
import android.os.Bundle;
import android.os.Environment;
import android.text.InputType;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.view.WindowInsets;
import android.view.WindowInsetsController;
import android.view.WindowManager;
import android.webkit.CookieManager;
import android.webkit.RenderProcessGoneDetail;
import android.webkit.ValueCallback;
import android.webkit.WebChromeClient;
import android.webkit.WebResourceError;
import android.webkit.WebResourceRequest;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import android.widget.Toast;

import java.util.List;

/** Список компьютеров и экран выбранного. */
public class MainActivity extends Activity {
    private static final int FILES = 1;
    private static final int BG = 0xFF14171C, CARD = 0xFF232933, FG = 0xFFEEF1F5, DIM = 0xFF9BA7B6, ACC = 0xFFFFB547, ON_ACC = 0xFF231700;

    private SharedPreferences prefs;
    private FrameLayout root;
    private ScrollView home;
    private LinearLayout list;
    private TextView message;
    private WebView web;
    private String opening;
    private ValueCallback<Uri[]> chooser;

    @Override
    protected void onCreate(Bundle state) {
        super.onCreate(state);
        prefs = getSharedPreferences("pult", MODE_PRIVATE);
        getWindow().setDecorFitsSystemWindows(false);
        root = new FrameLayout(this);
        root.setBackgroundColor(BG);
        root.setOnApplyWindowInsetsListener((v, in) -> {
            Insets ime = in.getInsets(WindowInsets.Type.ime());
            Insets b = in.getInsets(web != null ? WindowInsets.Type.displayCutout() : WindowInsets.Type.systemBars() | WindowInsets.Type.displayCutout());
            v.setPadding(b.left, b.top, b.right, Math.max(b.bottom, ime.bottom));
            return WindowInsets.CONSUMED;
        });
        setContentView(root);
        buildHome();
        if (state != null && state.getString("host") != null) open(state.getString("host"));
        else handle(getIntent());
    }

    @Override
    protected void onSaveInstanceState(Bundle out) {
        super.onSaveInstanceState(out);
        if (web != null) out.putString("host", opening);
    }

    @Override
    protected void onNewIntent(Intent i) {
        super.onNewIntent(i);
        handle(i);
    }

    /** Ссылка pult://open?host=… добавляет компьютер только с согласия человека. */
    private void handle(Intent i) {
        Uri u = i == null ? null : i.getData();
        if (u == null || !"pult".equals(u.getScheme())) return;
        i.setData(null);
        String h = Hosts.clean(u.getQueryParameter("host"));
        if (h == null) {
            toast("В ссылке нет адреса компьютера");
        } else if (hosts().contains(h)) {
            open(h);
        } else {
            new AlertDialog.Builder(this).setTitle("Добавить компьютер?")
                    .setMessage(h + "\n\nДобавляйте только свои компьютеры: на следующем экране нужно ввести пароль.")
                    .setPositiveButton("Добавить", (d, w) -> { save(Hosts.first(hosts(), h)); open(h); })
                    .setNegativeButton("Отмена", null).show();
        }
    }

    private List<String> hosts() { return Hosts.parse(prefs.getString("hosts", "")); }

    private void save(List<String> l) {
        prefs.edit().putString("hosts", String.join("\n", l)).apply();
        refresh();
    }

    // ---------- Список ----------

    private int dp(float v) { return Math.round(v * getResources().getDisplayMetrics().density); }

    private TextView text(String s, float size, int color) {
        TextView t = new TextView(this);
        t.setText(s);
        t.setTextSize(size);
        t.setTextColor(color);
        return t;
    }

    private void shape(View v, int color) {
        GradientDrawable g = new GradientDrawable();
        g.setColor(color);
        g.setCornerRadius(dp(18));
        v.setBackground(new RippleDrawable(ColorStateList.valueOf(0x33FFFFFF), g, null));
    }

    private void add(LinearLayout to, View v, int top) {
        LinearLayout.LayoutParams p = new LinearLayout.LayoutParams(-1, -2);
        p.topMargin = dp(top);
        to.addView(v, p);
    }

    private TextView button(String s, int bg, int fg, Runnable r) {
        TextView b = text(s, 16, fg);
        b.setGravity(Gravity.CENTER);
        b.setTypeface(Typeface.DEFAULT_BOLD);
        b.setPadding(dp(16), dp(15), dp(16), dp(15));
        shape(b, bg);
        b.setOnClickListener(v -> r.run());
        return b;
    }

    private void buildHome() {
        home = new ScrollView(this);
        LinearLayout box = new LinearLayout(this);
        box.setOrientation(LinearLayout.VERTICAL);
        box.setPadding(dp(20), dp(36), dp(20), dp(24));
        TextView t = text("Пульт", 34, FG);
        t.setTypeface(Typeface.DEFAULT_BOLD);
        add(box, t, 0);
        message = text("", 15, DIM);
        add(box, message, 6);
        list = new LinearLayout(this);
        list.setOrientation(LinearLayout.VERTICAL);
        add(box, list, 14);
        add(box, button("Добавить компьютер", ACC, ON_ACC, this::askHost), 18);
        add(box, button("Открыть Tailscale", CARD, FG, this::openTailscale), 10);
        home.addView(box);
        root.addView(home, new FrameLayout.LayoutParams(-1, -1));
        refresh();
    }

    private void refresh() {
        list.removeAllViews();
        List<String> l = hosts();
        message.setText(l.isEmpty() ? "Добавьте адрес, который Пульт показал на компьютере после установки." : "Нажмите, чтобы подключиться. Удержание убирает из списка.");
        message.setTextColor(DIM);
        for (String h : l) {
            LinearLayout card = new LinearLayout(this);
            card.setOrientation(LinearLayout.VERTICAL);
            card.setPadding(dp(18), dp(16), dp(18), dp(16));
            shape(card, CARD);
            TextView n = text(Hosts.title(h), 19, FG);
            n.setTypeface(Typeface.DEFAULT_BOLD);
            card.addView(n);
            card.addView(text(h, 13, DIM));
            card.setOnClickListener(v -> open(h));
            card.setOnLongClickListener(v -> {
                new AlertDialog.Builder(this).setTitle("Убрать " + Hosts.title(h) + " из списка?")
                        .setPositiveButton("Убрать", (d, w) -> { List<String> x = hosts(); x.remove(h); save(x); })
                        .setNegativeButton("Отмена", null).show();
                return true;
            });
            add(list, card, 10);
        }
    }

    private void askHost() {
        EditText e = new EditText(this);
        e.setHint("имя.сеть.ts.net");
        e.setSingleLine();
        e.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_URI);
        FrameLayout f = new FrameLayout(this);
        f.setPadding(dp(22), dp(8), dp(22), 0);
        f.addView(e);
        AlertDialog d = new AlertDialog.Builder(this).setTitle("Адрес компьютера").setView(f)
                .setPositiveButton("Добавить", null).setNegativeButton("Отмена", null).create();
        d.setOnShowListener(x -> d.getButton(AlertDialog.BUTTON_POSITIVE).setOnClickListener(v -> {
            String h = Hosts.clean(e.getText().toString());
            if (h == null) {
                e.setError("Нужен адрес, который заканчивается на .ts.net");
                return;
            }
            save(Hosts.first(hosts(), h));
            d.dismiss();
            open(h);
        }));
        d.show();
    }

    private void openTailscale() {
        Intent i = getPackageManager().getLaunchIntentForPackage("com.tailscale.ipn");
        launch(i != null ? i : new Intent(Intent.ACTION_VIEW, Uri.parse("https://play.google.com/store/apps/details?id=com.tailscale.ipn")));
    }

    private void launch(Intent i) {
        try {
            startActivity(i);
        } catch (ActivityNotFoundException e) {
            toast("Нечем открыть ссылку");
        }
    }

    private void toast(String s) { Toast.makeText(this, s, Toast.LENGTH_LONG).show(); }

    // ---------- Экран компьютера ----------

    private void open(String host) {
        closeWeb();
        opening = host;
        web = new WebView(this);
        web.setBackgroundColor(Color.BLACK);
        WebSettings s = web.getSettings();
        s.setJavaScriptEnabled(true);
        s.setDomStorageEnabled(true);
        s.setAllowFileAccess(false);
        s.setAllowContentAccess(false);
        s.setTextZoom(100);
        s.setUserAgentString(s.getUserAgentString() + " PultApp/2");
        web.setWebViewClient(new WebViewClient() {
            @Override
            public boolean shouldOverrideUrlLoading(WebView v, WebResourceRequest r) {
                Uri u = r.getUrl();
                if (!r.isForMainFrame()) return false;
                String h = "https".equals(u.getScheme()) && u.getPort() == -1 ? Hosts.clean(u.getHost()) : null;
                if (h != null) { // переход к другому своему компьютеру
                    opening = h;
                    save(Hosts.first(hosts(), h));
                    return false;
                }
                if ("https".equals(u.getScheme())) launch(new Intent(Intent.ACTION_VIEW, u));
                return true;
            }

            @Override
            public void onReceivedError(WebView v, WebResourceRequest r, WebResourceError e) {
                if (r.isForMainFrame() && v == web) fail("Не удалось подключиться к " + Hosts.title(opening) + ". Проверьте, что Tailscale включён на телефоне, а компьютер работает.");
            }

            @Override
            public boolean onRenderProcessGone(WebView v, RenderProcessGoneDetail d) {
                if (v == web) fail("Экран закрылся из-за нехватки памяти. Подключитесь ещё раз.");
                return true;
            }
        });
        web.setWebChromeClient(new WebChromeClient() {
            @Override
            public boolean onShowFileChooser(WebView v, ValueCallback<Uri[]> cb, FileChooserParams p) {
                if (chooser != null) chooser.onReceiveValue(null);
                chooser = cb;
                Intent i = new Intent(Intent.ACTION_GET_CONTENT).addCategory(Intent.CATEGORY_OPENABLE).setType("*/*").putExtra(Intent.EXTRA_ALLOW_MULTIPLE, true);
                try {
                    startActivityForResult(i, FILES);
                } catch (ActivityNotFoundException e) {
                    chooser = null;
                    return false;
                }
                return true;
            }
        });
        web.setDownloadListener((url, ua, cd, type, len) -> {
            Uri u = Uri.parse(url);
            String name = u.getLastPathSegment();
            if (!"https".equals(u.getScheme()) || Hosts.clean(u.getHost()) == null || name == null) return;
            DownloadManager.Request q = new DownloadManager.Request(u);
            String c = CookieManager.getInstance().getCookie(url);
            if (c != null) q.addRequestHeader("Cookie", c);
            q.setNotificationVisibility(DownloadManager.Request.VISIBILITY_VISIBLE_NOTIFY_COMPLETED);
            q.setDestinationInExternalPublicDir(Environment.DIRECTORY_DOWNLOADS, name.replace('/', '_'));
            getSystemService(DownloadManager.class).enqueue(q);
            toast("Скачиваю в «Загрузки»: " + name);
        });
        root.addView(web, new FrameLayout.LayoutParams(-1, -1));
        home.setVisibility(View.GONE);
        fullscreen(true);
        web.requestFocus();
        web.loadUrl("https://" + host + "/");
    }

    private void fail(String s) {
        closeWeb();
        message.setText(s);
        message.setTextColor(0xFFFF9D8A);
    }

    private void closeWeb() {
        if (web == null) return;
        WebView w = web;
        web = null;
        root.removeView(w);
        w.destroy();
        home.setVisibility(View.VISIBLE);
        refresh();
        fullscreen(false);
    }

    private void fullscreen(boolean on) {
        WindowInsetsController c = getWindow().getInsetsController();
        if (c != null) {
            c.setSystemBarsBehavior(WindowInsetsController.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE);
            if (on) c.hide(WindowInsets.Type.systemBars());
            else c.show(WindowInsets.Type.systemBars());
        }
        if (on) getWindow().addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
        else getWindow().clearFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
        root.requestApplyInsets();
    }

    @Override
    protected void onActivityResult(int code, int result, Intent data) {
        super.onActivityResult(code, result, data);
        if (code != FILES || chooser == null) return;
        Uri[] out = null;
        if (result == RESULT_OK && data != null) {
            if (data.getClipData() != null) {
                out = new Uri[data.getClipData().getItemCount()];
                for (int i = 0; i < out.length; i++) out[i] = data.getClipData().getItemAt(i).getUri();
            } else if (data.getData() != null) {
                out = new Uri[]{data.getData()};
            }
        }
        chooser.onReceiveValue(out);
        chooser = null;
    }

    @Override
    @SuppressWarnings("deprecation")
    public void onBackPressed() {
        if (web == null) {
            super.onBackPressed();
            return;
        }
        WebView w = web;
        w.evaluateJavascript("!!(window.pultBack && pultBack())", r -> {
            if (w == web && !"true".equals(r)) closeWeb();
        });
    }

    @Override
    protected void onPause() {
        CookieManager.getInstance().flush();
        if (web != null) web.onPause(); // в фоне экран не передаётся
        super.onPause();
    }

    @Override
    protected void onResume() {
        super.onResume();
        if (web != null) {
            web.onResume();
            fullscreen(true);
        }
    }

    @Override
    protected void onDestroy() {
        if (web != null) web.destroy();
        super.onDestroy();
    }
}
