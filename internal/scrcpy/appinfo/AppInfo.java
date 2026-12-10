package onrdp;

import android.content.Context;
import android.content.pm.ApplicationInfo;
import android.content.pm.PackageManager;
import android.graphics.Bitmap;
import android.graphics.Canvas;
import android.graphics.drawable.Drawable;
import android.os.Looper;
import android.util.Base64;
import org.json.JSONObject;

import java.io.ByteArrayOutputStream;

// A shell process has no Application. Use its system context to resolve the
// installed resources, including localized labels and adaptive launcher icons.
public final class AppInfo {
    public static void main(String[] packages) throws Exception {
        Looper.prepareMainLooper();
        Class<?> thread = Class.forName("android.app.ActivityThread");
        Object system = thread.getMethod("systemMain").invoke(null);
        Context context = (Context) thread.getMethod("getSystemContext").invoke(system);
        PackageManager pm = context.getPackageManager();
        for (String pkg : packages) {
            JSONObject result = new JSONObject();
            try {
                ApplicationInfo app = pm.getApplicationInfo(pkg, 0);
                result.put("package", pkg);
                result.put("label", app.loadLabel(pm).toString());
                Drawable icon = app.loadIcon(pm);
                Bitmap bitmap = Bitmap.createBitmap(48, 48, Bitmap.Config.ARGB_8888);
                icon.setBounds(0, 0, bitmap.getWidth(), bitmap.getHeight());
                icon.draw(new Canvas(bitmap));
                ByteArrayOutputStream bytes = new ByteArrayOutputStream();
                bitmap.compress(Bitmap.CompressFormat.PNG, 100, bytes);
                result.put("icon", Base64.encodeToString(bytes.toByteArray(), Base64.NO_WRAP));
            } catch (Exception ignored) {
                // A package may have disappeared, or only its label may be available.
            }
            System.out.println(result);
        }
        System.exit(0);
    }
}
