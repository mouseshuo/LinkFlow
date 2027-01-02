package io.github.mouseshuo.linkflow;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.Intent;
import android.net.ConnectivityManager;
import android.net.LinkProperties;
import android.net.Network;
import android.net.NetworkCapabilities;
import android.net.TrafficStats;
import android.os.Build;
import android.os.Handler;
import android.os.IBinder;
import android.os.Looper;
import java.lang.ref.WeakReference;
import java.net.NetworkInterface;
import java.util.Collections;
import java.util.HashMap;
import java.util.HashSet;
import java.util.Map;
import java.util.Set;

public final class CoreService extends Service {
    private static final String CHANNEL = "linkflow-local";
    private static final String STOP = "io.github.mouseshuo.linkflow.STOP";
    private static WeakReference<MainActivity> window = new WeakReference<>(null);
    private static volatile CoreService running;
    private static boolean stopped;
    private final Handler main = new Handler(Looper.getMainLooper());
    private Map<Network, String> lastLinks = Collections.emptyMap();
    private long linkGeneration;

    // Called synchronously by the Go sampler, never on the UI thread. Only
    // totals and a local change counter cross JNI. No periodic service task.
    @SuppressWarnings("deprecation")
    private static long[] readActivity() {
        CoreService service = running;
        if (service == null) return null;
        try {
            ConnectivityManager cm = service.getSystemService(ConnectivityManager.class);
            Map<Network, String> links = new HashMap<>();
            for (Network network : cm.getAllNetworks()) {
                NetworkCapabilities caps = cm.getNetworkCapabilities(network);
                if (caps == null) return null;
                if (caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN) ||
                        !caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_VPN)) {
                    if (Build.VERSION.SDK_INT < 31) return null;
                    continue;
                }
                if (!caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) &&
                        !caps.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR) &&
                        !caps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET) &&
                        !caps.hasTransport(NetworkCapabilities.TRANSPORT_BLUETOOTH) &&
                        !caps.hasTransport(NetworkCapabilities.TRANSPORT_USB)) continue;
                if (Build.VERSION.SDK_INT >= 28 &&
                        !caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_SUSPENDED)) continue;
                LinkProperties props = cm.getLinkProperties(network);
                if (props == null || props.getInterfaceName() == null || props.getInterfaceName().isEmpty()) return null;
                links.put(network, props.getInterfaceName());
            }
            if (links.isEmpty()) return null;
            Set<String> names = new HashSet<>(links.values());
            long rx = 0, tx = 0;
            if (Build.VERSION.SDK_INT >= 31) {
                for (String name : names) {
                    long received = TrafficStats.getRxBytes(name);
                    long sent = TrafficStats.getTxBytes(name);
                    if (received < 0 || sent < 0) return null;
                    rx = Math.addExact(rx, received);
                    tx = Math.addExact(tx, sent);
                }
            } else {
                // API 26-30 exposes only system totals. Reject unknown active
                // adapters, including VPNs and stacked translation interfaces.
                for (NetworkInterface n : Collections.list(NetworkInterface.getNetworkInterfaces())) {
                    if (n.isUp() && !n.isLoopback() && !names.remove(n.getName())) return null;
                }
                if (!names.isEmpty()) return null;
                rx = TrafficStats.getTotalRxBytes();
                tx = TrafficStats.getTotalTxBytes();
            }
            if (rx < 0 || tx < 0 || service != running) return null;
            if (!links.equals(service.lastLinks)) {
                service.lastLinks = links;
                service.linkGeneration++;
            }
            return new long[]{rx, tx, service.linkGeneration};
        } catch (Exception ignored) {
            return null;
        }
    }

    // Activity and service callbacks run on the main thread. A paused singleTask
    // window must also be closed when the notification's stop action arrives.
    static void connect(MainActivity activity, boolean freshLaunch) {
        if (freshLaunch) stopped = false;
        if (stopped) {
            activity.closeConsole();
            return;
        }
        window = new WeakReference<>(activity);
        if (running == null) {
            activity.startForegroundService(new Intent(activity, CoreService.class));
        } else {
            running.connectWindow(false);
        }
    }

    static void stopByUser() {
        stopped = true;
        CoreService service = running;
        running = null;
        MainActivity activity = window.get();
        window.clear();
        if (activity != null && !activity.isDestroyed()) activity.closeConsole();
        if (service != null) service.stopSelf();
    }

    private void connectWindow(boolean start) {
        Core.WORK.execute(() -> {
            if (running != this) return;
            Core.updateNetworks();
            if (running != this) return;
            String url = start ? Core.start(Core.home(this)) : Core.currentURL();
            main.post(() -> {
                if (running != this) return;
                boolean ready = url != null && url.startsWith("http://127.0.0.1:");
                if (!ready && !start) {
                    stopByUser();
                    return;
                }
                MainActivity activity = window.get();
                if (activity != null && !activity.isDestroyed() && !activity.isFinishing()) {
                    activity.showConsole(url);
                }
                if (!ready) stopSelf();
            });
        });
    }
    private final ConnectivityManager.NetworkCallback callback = new ConnectivityManager.NetworkCallback() {
        @Override public void onAvailable(Network network) { Core.WORK.execute(Core::updateNetworks); }
        @Override public void onLost(Network network) { Core.WORK.execute(Core::updateNetworks); }
    };
    @Override public void onCreate() {
        super.onCreate();
        NotificationManager manager = getSystemService(NotificationManager.class);
        manager.createNotificationChannel(new NotificationChannel(CHANNEL, "设备连接", NotificationManager.IMPORTANCE_LOW));
        Intent app = new Intent(this, MainActivity.class).setFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP);
        PendingIntent open = PendingIntent.getActivity(this, 0, app, PendingIntent.FLAG_IMMUTABLE);
        PendingIntent stop = PendingIntent.getService(this, 1, new Intent(this, CoreService.class).setAction(STOP), PendingIntent.FLAG_IMMUTABLE);
        Notification note = new Notification.Builder(this, CHANNEL).setContentTitle("LinkFlow 汇流")
                .setContentText("设备连接服务运行中 · 轻触查看状态").setSmallIcon(R.drawable.status)
                .setOngoing(true).setContentIntent(open)
                .addAction(new Notification.Action.Builder(null, "停止服务", stop).build()).build();
        startForeground(41, note);
        try { getSystemService(ConnectivityManager.class).registerDefaultNetworkCallback(callback); }
        catch (RuntimeException ignored) {}
    }
    @Override public int onStartCommand(Intent intent, int flags, int startId) {
        if (intent != null && STOP.equals(intent.getAction())) {
            stopByUser();
        }
        if (stopped) {
            stopSelf();
            return START_NOT_STICKY;
        }
        if (running != this) {
            running = this;
            connectWindow(true);
        }
        return START_NOT_STICKY;
    }
    @Override public void onDestroy() {
        if (running == this) running = null;
        try { getSystemService(ConnectivityManager.class).unregisterNetworkCallback(callback); }
        catch (RuntimeException ignored) {}
        Core.WORK.execute(Core::stop);
        stopForeground(STOP_FOREGROUND_REMOVE);
        super.onDestroy();
    }
    @Override public IBinder onBind(Intent intent) { return null; }
}
