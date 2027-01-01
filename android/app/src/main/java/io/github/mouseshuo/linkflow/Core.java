package io.github.mouseshuo.linkflow;

import android.content.Context;
import android.net.wifi.WifiManager;
import java.io.File;
import java.net.Inet4Address;
import java.net.InetAddress;
import java.net.NetworkInterface;
import java.util.Collections;
import java.util.concurrent.Executors;
import java.util.concurrent.ExecutorService;
import org.json.JSONArray;
import org.json.JSONObject;

final class Core {
    static { System.loadLibrary("linkflow"); }
    static final ExecutorService WORK = Executors.newSingleThreadExecutor();
    static native String start(String directory);
    // androidLink in mobile_android.go issues a ticket for an existing core,
    // but requires an absolute home before it can create a new one.
    static String currentURL() {
        return start("");
    }
    static native void stop();
    static native void networks(String networks);
    static String home(Context context) {
        return new File(context.getNoBackupFilesDir(), "LinkFlow").getAbsolutePath();
    }
    static void updateNetworks() {
        JSONArray cards = new JSONArray();
        try {
            for (NetworkInterface n : Collections.list(NetworkInterface.getNetworkInterfaces())) {
                if (!n.isUp() || n.isLoopback()) continue;
                for (InetAddress a : Collections.list(n.getInetAddresses())) {
                    if (a instanceof Inet4Address && !a.isLinkLocalAddress()) {
                        cards.put(new JSONObject().put("Name", n.getName()).put("Address", a.getHostAddress()));
                    }
                }
            }
            networks(cards.toString());
        } catch (Exception ignored) {
            // The connection code works even if an OEM blocks adapter enumeration.
        }
    }
}
