package io.github.mouseshuo.linkflow;

import android.content.ContentResolver;
import android.net.Uri;
import android.os.Bundle;
import android.system.ErrnoException;
import android.system.Os;
import android.system.OsConstants;
import android.system.StructStat;
import java.io.File;
import java.io.FileDescriptor;
import java.io.FileInputStream;
import java.io.IOException;
import java.io.OutputStream;
import java.util.Arrays;
import java.util.HashMap;
import java.util.Locale;
import java.util.Map;
import java.util.UUID;
import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

// Only opaque handles from the most recent listing cross back from the WebView.
final class CompletedDownloads {
    private final File folder;
    private final Map<String, Entry> entries = new HashMap<>();

    CompletedDownloads(String home) {
        folder = new File(home, "Downloads");
    }

    private void checkFolder() throws ErrnoException, IOException {
        if (!OsConstants.S_ISDIR(Os.lstat(folder.getParent()).st_mode)
                || !OsConstants.S_ISDIR(Os.lstat(folder.getPath()).st_mode)) {
            throw new IOException("Invalid download directory");
        }
    }

    String list() {
        entries.clear();
        JSONArray files = new JSONArray();
        try {
            checkFolder();
            String[] names = folder.list();
            if (names == null) return null;
            for (String name : names) {
                if (!validName(name)) continue;
                File file = new File(folder, name);
                StructStat stat;
                try {
                    stat = Os.lstat(file.getPath());
                } catch (ErrnoException e) {
                    // A transfer may have finished or disappeared during the listing.
                    if (e.errno == OsConstants.ENOENT) continue;
                    throw e;
                }
                if (!regular(stat)) continue;
                String id = UUID.randomUUID().toString();
                entries.put(id, new Entry(file, identity(stat)));
                files.put(new JSONObject().put("id", id).put("name", name)
                        .put("size", stat.st_size).put("modified", stat.st_mtime * 1000L));
            }
            return files.toString();
        } catch (ErrnoException e) {
            return e.errno == OsConstants.ENOENT ? "[]" : null;
        } catch (IOException | JSONException | SecurityException e) {
            return null;
        }
    }

    Entry find(String id) {
        return entries.get(id);
    }

    // The system document picker can outlive the Activity (e.g. on rotation).
    // Keep the original identity so a replacement with the same name is rejected.
    Entry restore(Bundle saved) {
        String name = saved.getString("downloadName");
        long[] identity = saved.getLongArray("downloadIdentity");
        if (name == null || !validName(name) || identity == null || identity.length != 4) return null;
        return new Entry(new File(folder, name), identity);
    }

    private static boolean validName(String name) {
        if (name.isEmpty() || name.startsWith(".") || name.endsWith(".")
                || !name.equals(name.trim()) || name.indexOf('/') >= 0 || name.indexOf('\\') >= 0
                || name.toLowerCase(Locale.ROOT).endsWith(".part")) return false;
        return name.codePoints().noneMatch(c -> Character.isISOControl(c)
                || Character.getType(c) == Character.FORMAT);
    }

    private static boolean regular(StructStat stat) {
        return OsConstants.S_ISREG(stat.st_mode) && stat.st_nlink == 1;
    }

    private static long[] identity(StructStat stat) {
        return new long[]{stat.st_dev, stat.st_ino, stat.st_mtime, stat.st_size};
    }

    final class Entry {
        private final File file;
        private final long[] original;

        private Entry(File file, long[] original) {
            this.file = file;
            this.original = original;
        }

        String name() { return file.getName(); }
        long size() { return original[3]; }

        void save(Bundle state) {
            state.putString("downloadName", name());
            state.putLongArray("downloadIdentity", original);
        }

        private void verify(StructStat current) throws IOException {
            if (!regular(current) || !Arrays.equals(original, identity(current))) {
                throw new IOException("Download changed");
            }
        }

        void delete() throws IOException, ErrnoException {
            checkFolder();
            verify(Os.lstat(file.getPath()));
            Os.remove(file.getPath());
        }

        void copyTo(ContentResolver resolver, Uri target) throws IOException, ErrnoException {
            checkFolder();
            FileDescriptor fd = Os.open(file.getPath(), OsConstants.O_RDONLY | OsConstants.O_NOFOLLOW
                    | OsConstants.O_NONBLOCK | OsConstants.O_CLOEXEC, 0);
            // FileInputStream does not take ownership of a caller-supplied fd on Android.
            try (FileInputStream input = new FileInputStream(fd)) {
                verify(Os.fstat(fd));
                try (OutputStream output = resolver.openOutputStream(target, "wt")) {
                    if (output == null) throw new IOException("Cannot open destination");
                    byte[] buffer = new byte[65536];
                    for (int count; (count = input.read(buffer)) != -1;) output.write(buffer, 0, count);
                }
            } finally {
                Os.close(fd);
            }
        }
    }
}
