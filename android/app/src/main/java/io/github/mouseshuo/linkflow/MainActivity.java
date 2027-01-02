package io.github.mouseshuo.linkflow;

import android.Manifest;
import android.app.Activity;
import android.app.AlertDialog;
import android.content.ActivityNotFoundException;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.content.pm.PackageInfo;
import android.provider.Settings;
import java.io.File;
import java.io.FileInputStream;
import java.security.MessageDigest;
import java.util.Arrays;
import android.graphics.Color;
import android.net.Uri;
import android.net.wifi.WifiManager;
import android.os.Build;
import android.os.Bundle;
import android.os.SystemClock;
import android.text.format.Formatter;
import android.util.JsonReader;
import android.util.JsonToken;
import android.view.Gravity;
import android.view.View;
import android.view.WindowInsets;
import android.webkit.JavascriptInterface;
import android.webkit.WebResourceRequest;
import android.webkit.WebResourceResponse;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.FrameLayout;
import android.widget.TextView;
import android.widget.Toast;
import java.io.ByteArrayInputStream;
import java.io.InputStreamReader;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.Proxy;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import org.json.JSONObject;

public final class MainActivity extends Activity {
    private WebView web;
    private TextView label;
    private volatile String origin;
    private boolean freshLaunch;
    private volatile boolean focused;
    private String export;
    private WifiManager.MulticastLock discover;
    private static final int CAMERA = 61, SCAN = 62, SAVE = 63, SAVE_DOWNLOAD = 64;
    private CompletedDownloads downloads;
    private CompletedDownloads.Entry pendingDownload;
    private AlertDialog deleteDialog;

    @Override public void onCreate(Bundle saved) {
        super.onCreate(saved);
        freshLaunch = saved == null;
        downloads = new CompletedDownloads(Core.home(this));
        if (saved != null) pendingDownload = downloads.restore(saved);
        FrameLayout frame = new FrameLayout(this);
        frame.setBackgroundColor(Color.rgb(245,247,254));
        frame.setOnApplyWindowInsetsListener((v,insets) -> {
            if (Build.VERSION.SDK_INT >= 30) {
                android.graphics.Insets bars = insets.getInsets(WindowInsets.Type.systemBars() | WindowInsets.Type.ime() | WindowInsets.Type.displayCutout());
                v.setPadding(bars.left, bars.top, bars.right, bars.bottom);
            } else v.setPadding(0,insets.getSystemWindowInsetTop(),0,insets.getSystemWindowInsetBottom());
            return insets;
        });
        web = new WebView(this);
        label = new TextView(this);
        label.setGravity(Gravity.CENTER);
        label.setTextSize(18);
        label.setTextColor(Color.rgb(58,85,220));
        label.setText("LinkFlow  汇流");
        frame.addView(web);
        frame.addView(label);
        setContentView(frame);
        WebSettings config = web.getSettings();
        config.setJavaScriptEnabled(true);
        config.setDomStorageEnabled(true);
        config.setAllowContentAccess(false);
        config.setAllowFileAccess(false);
        config.setMixedContentMode(WebSettings.MIXED_CONTENT_NEVER_ALLOW);
        config.setCacheMode(WebSettings.LOAD_NO_CACHE);
        config.setGeolocationEnabled(false);
        config.setSaveFormData(false);
        web.setImportantForAutofill(View.IMPORTANT_FOR_AUTOFILL_NO_EXCLUDE_DESCENDANTS);
        web.setWebViewClient(new WebViewClient() {
            @Override public boolean shouldOverrideUrlLoading(WebView v, WebResourceRequest r) {
                Uri uri = r.getUrl();
                if (isLocal(uri)) return false;
                if (r.isForMainFrame() && r.hasGesture() && ("https".equals(uri.getScheme()) || "http".equals(uri.getScheme()))) {
                    try { startActivity(new Intent(Intent.ACTION_VIEW, uri)); }
                    catch (ActivityNotFoundException e) { hint("没有可用的浏览器"); }
                }
                return true;
            }
            @Override public WebResourceResponse shouldInterceptRequest(WebView v, WebResourceRequest r) {
                Uri uri = r.getUrl();
                if (isLocal(uri) || (!r.isForMainFrame() && uri.toString().startsWith("data:image/"))) return null;
                return new WebResourceResponse("text/plain","UTF-8",new ByteArrayInputStream(new byte[0]));
            }
            @Override public void onPageFinished(WebView view, String url) {
                if (!isLocal(Uri.parse(url))) return;
                label.setVisibility(View.GONE);
                view.clearHistory();
            }
        });
        web.addJavascriptInterface(new Bridge(), "LinkFlowAndroid");
        if (Build.VERSION.SDK_INT >= 33) {
            getOnBackInvokedDispatcher().registerOnBackInvokedCallback(android.window.OnBackInvokedDispatcher.PRIORITY_DEFAULT, this::handleBack);
        }
    }

    void closeConsole() {
        origin = null;
        web.stopLoading();
        finishAndRemoveTask();
    }

    void showConsole(String url) {
        if (url == null || !url.startsWith("http://127.0.0.1:")) {
            origin = null;
            web.setVisibility(View.INVISIBLE);
            label.setVisibility(View.VISIBLE);
            label.setText(url == null ? "本机服务启动失败，请重新打开应用" : url);
            return;
        }
        Uri uri = Uri.parse(url);
        if (isLocal(uri)) return;
        origin = uri.getEncodedAuthority();
        web.setVisibility(View.VISIBLE);
        web.loadUrl(url);
    }

    private boolean isLocal(Uri uri) {
        String authority = origin;
        return authority != null && "http".equals(uri.getScheme()) && authority.equals(uri.getEncodedAuthority());
    }
    private void hint(String message) {
        Toast.makeText(this, message, Toast.LENGTH_SHORT).show();
    }
    private void handleBack() {
        web.evaluateJavascript("typeof window.linkFlowBack==='function'&&window.linkFlowBack()", value -> {
            if (!"true".equals(value)) moveTaskToBack(true);
        });
    }
    @Override public void onBackPressed() { handleBack(); }

    @Override public void onRequestPermissionsResult(int code, String[] permissions, int[] grants) {
        super.onRequestPermissionsResult(code,permissions,grants);
        if (code == CAMERA) {
            if (grants.length > 0 && grants[0] == PackageManager.PERMISSION_GRANTED) openScanner();
            else hint("未授予相机权限，可粘贴连接码。");
        }
    }
    private void openScanner() {
        if (checkSelfPermission(Manifest.permission.CAMERA) != PackageManager.PERMISSION_GRANTED) {
            requestPermissions(new String[]{Manifest.permission.CAMERA}, CAMERA);
        } else startActivityForResult(new Intent(this, ScanActivity.class), SCAN);
    }
    @Override protected void onActivityResult(int code, int result, Intent data) {
        super.onActivityResult(code,result,data);
        if (code == INSTALL_PERMISSION) {
            if (!getPackageManager().canRequestPackageInstalls()) {
                pendingUpdate = pendingOrigin = null;
                hint("未授予安装权限，稍后可重试");
            }
            return;
        }
        if (code == SAVE_DOWNLOAD) {
            CompletedDownloads.Entry source=pendingDownload;
            pendingDownload=null;
            if (result!=RESULT_OK || data==null || data.getData()==null) return;
            Uri target=data.getData();
            if (source==null || !"content".equals(target.getScheme())) {
                hint("导出中断，请重新选择文件");
                return;
            }
            new Thread(() -> {
                try {
                    source.copyTo(getContentResolver(), target);
                    runOnUiThread(()->hint("文件已导出"));
                } catch (Exception e) {runOnUiThread(()->hint("导出失败，请检查源文件和存储空间"));}
            }, "LinkFlow file export").start();
            return;
        }
        if (code == SCAN && result == RESULT_OK && data != null) {
            String value = data.getStringExtra("code");
            if (value != null && value.matches("(?:lfc1\\.[a-zA-Z0-9_-]{72}|lfc2\\.[a-zA-Z0-9_-]{96,295})"))
                web.evaluateJavascript("window.linkFlowConnection("+JSONObject.quote(value)+")",null);
        }
        if (code == SAVE) {
            String csv=export;
            export=null;
            if (result != RESULT_OK || data == null || data.getData()==null || csv==null) return;
            Uri uri = data.getData();
            Core.WORK.execute(() -> {
                try (OutputStream output=getContentResolver().openOutputStream(uri,"w")) {
                    if (output==null) throw new java.io.IOException();
                    output.write(("\ufeff"+csv).getBytes(StandardCharsets.UTF_8));
                    runOnUiThread(() -> hint("已导出记录"));
                } catch (Exception e) {runOnUiThread(() -> hint("无法保存记录"));}
            });
        }
    }
    @Override protected void onResume() {
        super.onResume();
        if (isFinishing()) return;
        CoreService.connect(this, freshLaunch);
        freshLaunch = false;
        if (isFinishing()) return;
        if (origin != null) web.evaluateJavascript("window.linkFlowResumed?.()", null);
        try {
            if (discover==null) {
                WifiManager wm = getApplicationContext().getSystemService(WifiManager.class);
                if (wm!=null) {discover=wm.createMulticastLock("LinkFlow discovery");discover.setReferenceCounted(false);}
            }
            if (discover!=null && !discover.isHeld()) discover.acquire();
        } catch (RuntimeException ignored) {}
    }
    @Override protected void onPause() {
        focused = false;
        if (discover!=null && discover.isHeld()) discover.release();
        super.onPause();
    }
    @Override protected void onSaveInstanceState(Bundle state) {
        if (pendingDownload != null) pendingDownload.save(state);
        super.onSaveInstanceState(state);
    }
    @Override public void onWindowFocusChanged(boolean hasFocus) {
        super.onWindowFocusChanged(hasFocus);
        focused = hasFocus;
        if (hasFocus && pendingUpdate != null && getPackageManager().canRequestPackageInstalls()) {
            String sha256 = pendingUpdate;
            String authority = pendingOrigin;
            pendingUpdate = pendingOrigin = null;
            if (authority == null || !authority.equals(origin)) { hint(DOWNLOAD_UNKNOWN); return; }
            requestInstall(sha256);
        }
    }
    @Override protected void onDestroy() {
        origin = null;
        if (deleteDialog != null) deleteDialog.dismiss();
        web.removeJavascriptInterface("LinkFlowAndroid");
        web.destroy();
        super.onDestroy();
    }
    private void refreshDownloads() {
        if (!isFinishing() && !isDestroyed()) {
            web.evaluateJavascript("window.linkFlowDownloadsChanged?.()", null);
        }
    }

    private void confirmDelete(CompletedDownloads.Entry file) {
        if (isFinishing() || isDestroyed() || deleteDialog != null) return;
        deleteDialog = new AlertDialog.Builder(this)
                .setTitle("删除应用内的文件？")
                .setMessage(file.name() + "\n" + Formatter.formatFileSize(this, file.size())
                        + "\n\n删除后无法恢复。已导出的副本不受影响。")
                .setNegativeButton("取消", null)
                .setPositiveButton("删除", (dialog, which) -> {
                    try {
                        file.delete();
                        hint("已删除应用内的文件");
                    } catch (Exception e) {
                        hint("删除失败，文件可能已变更");
                    }
                    refreshDownloads();
                }).create();
        deleteDialog.setOnDismissListener(dialog -> deleteDialog = null);
        deleteDialog.show();
    }

    private boolean installing;
    private String pendingUpdate, pendingOrigin;
    private static final int INSTALL_PERMISSION = 65;
    private static final String DOWNLOAD_UNKNOWN = "暂时无法确认下载状态，安装包已保留，请稍后重试";

    @SuppressWarnings("deprecation")
    private boolean validUpdate(File file, String sha256) throws Exception {
        MessageDigest hash = MessageDigest.getInstance("SHA-256");
        try (FileInputStream input = new FileInputStream(file)) {
            byte[] buffer = new byte[65536];
            int count;
            while ((count = input.read(buffer)) != -1) hash.update(buffer, 0, count);
        }
        StringBuilder value = new StringBuilder();
        for (byte b : hash.digest()) value.append(String.format("%02x", b & 255));
        if (!sha256.equals(value.toString())) return false;
        PackageManager pm = getPackageManager();
        PackageInfo next = pm.getPackageArchiveInfo(file.getAbsolutePath(), PackageManager.GET_SIGNATURES);
        PackageInfo current = pm.getPackageInfo(getPackageName(), PackageManager.GET_SIGNATURES);
        return next != null && current.packageName.equals(next.packageName)
                && next.versionCode > current.versionCode && current.signatures != null
                && current.signatures.length > 0 && Arrays.equals(current.signatures, next.signatures);
    }

    // Read the same private console session as the local client. Bind it to
    // the current WebView's loopback port and never forward its bearer token.
    private Boolean downloadRunning(String authority) {
        HttpURLConnection request = null;
        try {
            File runtime = new File(Core.home(this), "runtime.json");
            if (!authority.matches("127\\.0\\.0\\.1:[1-9][0-9]{0,4}") || runtime.length() >= 1024) return null;
            JSONObject access = new JSONObject(new String(Files.readAllBytes(runtime.toPath()), StandardCharsets.UTF_8));
            Object key = access.opt("Key");
            if (!authority.equals(access.opt("Addr")) || !(key instanceof String)
                    || !((String) key).matches("[A-Za-z0-9_-]{64}")) return null;
            URL url = new URL("http://" + authority + "/api/download-status");
            if (url.getPort() > 65535 || !authority.equals(origin)) return null;
            request = (HttpURLConnection) url.openConnection(Proxy.NO_PROXY);
            request.setInstanceFollowRedirects(false);
            request.setUseCaches(false);
            request.setConnectTimeout(1000);
            request.setReadTimeout(1500);
            request.setRequestProperty("Authorization", "Bearer " + key);
            if (request.getResponseCode() != HttpURLConnection.HTTP_OK
                    || request.getContentLengthLong() > (1 << 20)) return null;
            try (JsonReader json = new JsonReader(new InputStreamReader(request.getInputStream(), StandardCharsets.UTF_8))) {
                Boolean running = null;
                json.beginObject();
                while (json.hasNext()) {
                    if (!"Running".equals(json.nextName())) {
                        json.skipValue();
                    } else {
                        if (running != null || json.peek() != JsonToken.BOOLEAN) return null;
                        running = json.nextBoolean();
                    }
                }
                json.endObject();
                return json.peek() == JsonToken.END_DOCUMENT ? running : null;
            }
        } catch (Exception ignored) {
            return null;
        } finally {
            if (request != null) request.disconnect();
        }
    }

    private void requestInstall(String sha256) {
        if (installing || !focused || isFinishing() || isDestroyed()) return;
        final String authority = origin;
        if (authority == null) { hint(DOWNLOAD_UNKNOWN); return; }
        if (!getPackageManager().canRequestPackageInstalls()) {
            pendingUpdate = sha256;
            pendingOrigin = authority;
            try {
                hint("请允许汇流安装应用，然后返回继续更新");
                startActivityForResult(new Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES,
                        Uri.parse("package:" + getPackageName())), INSTALL_PERMISSION);
            } catch (RuntimeException e) { pendingUpdate = pendingOrigin = null; hint("请在系统设置中允许汇流安装应用"); }
            return;
        }
        installing = true;
        new Thread(() -> {
            boolean valid;
            try { valid = validUpdate(UpdateProvider.apk(this), sha256); }
            catch (Exception e) { valid = false; }
            final boolean verified = valid;
            // Permission settings and signature verification can both outlive
            // the web page's initial check. Require a fresh, explicit false.
            final long checkedAt = SystemClock.elapsedRealtime();
            final Boolean running = verified ? downloadRunning(authority) : null;
            runOnUiThread(() -> {
                installing = false;
                if (isFinishing() || isDestroyed()) return;
                if (!verified) { hint("安装包、版本或应用签名不匹配，请重新检查更新"); return; }
                if (!focused) { hint("请回到汇流点击安装更新"); return; }
                if (!authority.equals(origin) || running == null || SystemClock.elapsedRealtime() - checkedAt > 3000) {
                    hint(DOWNLOAD_UNKNOWN);
                    return;
                }
                if (running) { hint("本机有文件正在下载，安装包已保留，请等下载完成后再安装"); return; }
                try {
                    if (!getPackageManager().canRequestPackageInstalls()) {
                        hint("安装权限已关闭，安装包已保留，请重新授权后安装");
                        return;
                    }
                    startActivity(new Intent(Intent.ACTION_VIEW)
                            .setDataAndType(UpdateProvider.URI, UpdateProvider.MIME)
                            .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION));
                } catch (RuntimeException e) { hint("无法打开系统安装器，请检查安装权限"); }
            });
        }, "LinkFlow verify update").start();
    }

    private final class Bridge {
        // The loopback port changes on service restart, so WebView storage
        // cannot reliably remember that this version was already shown.
        @JavascriptInterface public boolean claimUpdateNotice(String version) {
            if (!focused || origin == null || version == null ||
                    !version.matches("[0-9]{1,7}\\.[0-9]{1,7}\\.[0-9]{1,7}")) return false;
            android.content.SharedPreferences prefs = getSharedPreferences("updates", MODE_PRIVATE);
            long now = System.currentTimeMillis(), age = now - prefs.getLong("shown", 0);
            if (version.equals(prefs.getString("version", "")) && age >= 0 && age < 86400000L) return false;
            prefs.edit().putString("version", version).putLong("shown", now).apply();
            return true;
        }
        @JavascriptInterface public void installUpdate(String sha256) {
            if (!focused || origin == null || sha256 == null || !sha256.matches("[0-9a-f]{64}")) return;
            runOnUiThread(() -> { if (focused) requestInstall(sha256); });
        }
        @JavascriptInterface public String listDownloads() {
            return origin == null ? null : downloads.list();
        }
        @JavascriptInterface public void deleteDownload(String id) {
            CompletedDownloads.Entry file = downloads.find(id);
            if (origin != null && file != null) runOnUiThread(() -> confirmDelete(file));
        }
        @JavascriptInterface public String pasteDownloadLink() {
            if (!focused || origin == null) return null;
            try {
                ClipData clip = getSystemService(ClipboardManager.class).getPrimaryClip();
                if (clip == null || clip.getItemCount() != 1) return null;
                CharSequence text = clip.getItemAt(0).getText();
                if (text == null || text.length() > 8192) return null;
                String link = text.toString().trim();
                return link.matches("(?i)https?://\\S+") ? link : null;
            } catch (RuntimeException e) { return null; }
        }
        @JavascriptInterface public void saveFile(String id) {
            CompletedDownloads.Entry source = downloads.find(id);
            if (origin == null || source == null) return;
            runOnUiThread(()->{
                if (isFinishing() || isDestroyed() || pendingDownload != null) return;
                pendingDownload=source;
                Intent save=new Intent(Intent.ACTION_CREATE_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE)
                        .setType("application/octet-stream").putExtra(Intent.EXTRA_TITLE,source.name());
                try {startActivityForResult(save,SAVE_DOWNLOAD);}
                catch (ActivityNotFoundException e) {pendingDownload=null;hint("无法打开文件选择器");}
            });
        }
        @JavascriptInterface public void scan() { runOnUiThread(MainActivity.this::openScanner); }
        @JavascriptInterface public void exit() {
            runOnUiThread(CoreService::stopByUser);
        }
        @JavascriptInterface public void saveCSV(String text) {
            if (text == null || text.length()>1048576) return;
            runOnUiThread(() -> {
                export=text;
                Intent save=new Intent(Intent.ACTION_CREATE_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE)
                        .setType("text/csv").putExtra(Intent.EXTRA_TITLE,"LinkFlow-events.csv");
                try { startActivityForResult(save,SAVE); }
                catch (ActivityNotFoundException e) {export=null;hint("无法打开文件选择器");}
            });
        }
    }
}
