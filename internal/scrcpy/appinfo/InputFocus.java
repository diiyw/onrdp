package onrdp;

import android.accessibilityservice.AccessibilityServiceInfo;
import android.app.UiAutomation;
import android.graphics.Point;
import android.graphics.Rect;
import android.graphics.RectF;
import android.os.Build;
import android.os.Bundle;
import android.os.HandlerThread;
import android.os.Looper;
import android.os.Parcelable;
import android.view.Display;
import android.view.accessibility.AccessibilityNodeInfo;
import android.view.accessibility.AccessibilityWindowInfo;

import java.io.DataInputStream;
import java.nio.charset.StandardCharsets;

// Invoked temporarily by the ADB shell. Return only geometry, never the
// editor's contents, selection offsets, or an accessibility tree.
public final class InputFocus {
    private static final String LOCATION = AccessibilityNodeInfo.EXTRA_DATA_TEXT_CHARACTER_LOCATION_KEY;

    private static Rect caret(AccessibilityNodeInfo node, Rect field) {
        int end = node.getTextSelectionEnd();
        if (Build.VERSION.SDK_INT < 26 || end < 0 || node.isPassword() || node.isShowingHintText()
                || !node.getAvailableExtraData().contains(LOCATION)) {
            return field;
        }
        Bundle args = new Bundle();
        args.putInt(AccessibilityNodeInfo.EXTRA_DATA_TEXT_CHARACTER_LOCATION_ARG_START_INDEX, Math.max(0, end - 1));
        args.putInt(AccessibilityNodeInfo.EXTRA_DATA_TEXT_CHARACTER_LOCATION_ARG_LENGTH, 1);
        if (node.refreshWithExtraData(LOCATION, args)) {
            Parcelable[] boxes = node.getExtras().getParcelableArray(LOCATION);
            if (boxes != null && boxes.length > 0 && boxes[0] instanceof RectF) {
                RectF box = (RectF) boxes[0];
                int x = Math.round(end == 0 ? box.left : box.right);
                Rect rect = new Rect(x, Math.round(box.top), x + 1, Math.round(box.bottom));
                if (rect.intersect(field)) return rect;
            }
        }
        return field;
    }

    private static AccessibilityNodeInfo editor(UiAutomation ui, int displayId) {
        AccessibilityNodeInfo node = ui.findFocus(AccessibilityNodeInfo.FOCUS_INPUT);
        if (node == null) return null;
        if (node.refresh() && node.isFocused() && node.isEditable() && node.isVisibleToUser()) {
            if (Build.VERSION.SDK_INT < 30) return node;
            AccessibilityWindowInfo window = node.getWindow();
            if (window != null) {
                int id = window.getDisplayId();
                window.recycle();
                if (id == displayId) return node;
            }
        }
        node.recycle();
        return null;
    }

    private static Rect focus(UiAutomation ui, int displayId, Point size) {
        AccessibilityNodeInfo node = editor(ui, displayId);
        if (node == null) return null;
        try {
            Rect field = new Rect();
            node.getBoundsInScreen(field);
            if (!field.intersect(0, 0, size.x, size.y)) return null;
            return caret(node, field);
        } finally {
            node.recycle();
        }
    }

    // Only use an explicit insertion action. ACTION_SET_TEXT replaces the
    // whole field and would require reading the user's existing text.
    private static boolean commit(UiAutomation ui, int displayId, String text) {
        AccessibilityNodeInfo node = editor(ui, displayId);
        if (node == null) return false;
        try {
            int action = node.getExtras().getInt("onrdp.action.COMMIT_TEXT");
            if (action == 0) return false;
            Bundle args = new Bundle();
            args.putCharSequence(AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE, text);
            return node.performAction(action, args);
        } finally {
            node.recycle();
        }
    }

    public static void main(String[] args) throws Exception {
        int id = Integer.parseInt(args[0]);
        if (Build.VERSION.SDK_INT < 24 || (id != 0 && Build.VERSION.SDK_INT < 30)) return;
        Looper.prepareMainLooper();
        Class<?> manager = Class.forName("android.hardware.display.DisplayManagerGlobal");
        Object global = manager.getMethod("getInstance").invoke(null);
        Display display = (Display) manager.getMethod("getRealDisplay", int.class).invoke(global, id);
        if (display == null) return;

        HandlerThread thread = new HandlerThread("focus");
        thread.start();
        Object connection = Class.forName("android.app.UiAutomationConnection").newInstance();
        UiAutomation ui = UiAutomation.class.getConstructor(Looper.class, Class.forName("android.app.IUiAutomationConnection"))
                .newInstance(thread.getLooper(), connection);
        UiAutomation.class.getMethod("connect", int.class).invoke(ui, UiAutomation.FLAG_DONT_SUPPRESS_ACCESSIBILITY_SERVICES);
        try {
            AccessibilityServiceInfo info = ui.getServiceInfo();
            info.flags |= AccessibilityServiceInfo.FLAG_RETRIEVE_INTERACTIVE_WINDOWS;
            ui.setServiceInfo(info);
            // Allow Android to publish the focused window after registration.
            Thread.sleep(100);
            Point size = new Point();
            System.out.println("ready");
            System.out.flush();
            DataInputStream in = new DataInputStream(System.in);
            for (;;) {
                int op = in.read();
                if (op == 2) {
                    int n = in.readInt();
                    if (n <= 0 || n > (1 << 18)) break;
                    byte[] bytes = new byte[n];
                    in.readFully(bytes);
                    System.out.println(commit(ui, id, new String(bytes, StandardCharsets.UTF_8)) ? "ok" : "unsupported");
                    System.out.flush();
                    continue;
                }
                if (op != 1) break;
                display.getRealSize(size);
                Rect rect = focus(ui, id, size);
                if (rect == null) rect = new Rect();
                System.out.println(size.x + " " + size.y + " " + rect.flattenToString());
                System.out.flush();
            }
        } finally {
            UiAutomation.class.getMethod("disconnect").invoke(ui);
            System.exit(0);
        }
    }
}
