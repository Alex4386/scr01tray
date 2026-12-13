package me.alex4386.utils.scr01tray.companion;

import android.os.IBinder;
import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;

/**
 * Reads and sets the SCR01's network mode through the phone binder (ITelephony).
 * Run as root under app_process, with the companion's APK as CLASSPATH:
 *
 *   state [sub]         print the mode, the POWER reason mask and the modem's mode
 *   hold MASK [sub]     set the POWER reason mask (in memory), then print state
 *   release [sub]       set the POWER reason mask to every type, then print state
 *   set MODE [sub]      set the saved mode (RILConstants), then print state
 *
 * Output is key=value lines with numbers only, for internal/netmode.ParseTool.
 * Exit codes: 0 done, 1 error, 2 no subscription, 3 a method is missing.
 * Java, not Kotlin, and no app classes: app_process loads no Kotlin runtime.
 */
public final class RadioTool {
    private static final int REASON_POWER = 0;
    // TelephonyManager.getAllNetworkTypesBitmask() on Android 11.
    private static final long ALL_R = 916479L;

    private Object phone;
    private Object sub;
    private long all;

    public static void main(String[] a) {
        int code;
        try {
            code = new RadioTool().run(a);
        } catch (NoSuchMethodException e) {
            System.out.println("unsupported=" + e.getMessage());
            code = 3;
        } catch (InvocationTargetException e) {
            Throwable cause = e.getCause() != null ? e.getCause() : e;
            System.out.println("error=" + cause.getClass().getSimpleName());
            code = 1;
        } catch (Throwable e) {
            System.out.println("error=" + e.getClass().getSimpleName());
            code = 1;
        }
        System.out.flush();
        System.exit(code);
    }

    private int run(String[] a) throws Exception {
        if (a.length == 0) {
            System.out.println("error=usage");
            return 1;
        }
        String command = a[0];
        boolean takesValue = command.equals("hold") || command.equals("set");
        if (!takesValue && !command.equals("state") && !command.equals("release")) {
            System.out.println("error=usage");
            return 1;
        }
        if (takesValue && (a.length < 2 || !numeric(a[1]))) {
            System.out.println("error=usage");
            return 1;
        }
        int subArg = takesValue ? 2 : 1;

        phone = service("phone", "com.android.internal.telephony.ITelephony$Stub");
        if (phone == null) {
            System.out.println("error=no phone service");
            return 1;
        }
        sub = service("isub", "com.android.internal.telephony.ISub$Stub");
        all = allTypes();

        int subId = a.length > subArg && numeric(a[subArg]) ? Integer.parseInt(a[subArg]) : defaultSub();
        if (subId < 0) {
            System.out.println("error=no subscription");
            return 2;
        }

        switch (command) {
            case "hold":
                return setMask(subId, Long.parseLong(a[1]) & all);
            case "release":
                return setMask(subId, all);
            case "set": {
                Method set = require("setPreferredNetworkType", int.class, int.class);
                Object ok = set.invoke(phone, subId, Integer.parseInt(a[1]));
                System.out.println("ok=" + ok);
                state(subId);
                return 0;
            }
            default:
                state(subId);
                return 0;
        }
    }

    private int setMask(int subId, long mask) throws Exception {
        Method set = require("setAllowedNetworkTypesForReason", int.class, int.class, long.class);
        Object ok = set.invoke(phone, subId, REASON_POWER, mask);
        System.out.println("ok=" + ok);
        state(subId);
        return 0;
    }

    private void state(int subId) throws Exception {
        System.out.println("sub=" + subId);
        System.out.println("slot=" + slot(subId));
        System.out.println("all=" + all);
        Method power = method("getAllowedNetworkTypesForReason", int.class, int.class);
        Method effective = method("getEffectiveAllowedNetworkTypes", int.class);
        if (power != null && effective != null) {
            System.out.println("power=" + power.invoke(phone, subId, REASON_POWER));
            System.out.println("effective=" + effective.invoke(phone, subId));
            System.out.println("reason_api=1");
        } else {
            // No reason API: nothing can limit the types this way.
            System.out.println("power=" + all);
            System.out.println("effective=" + all);
            System.out.println("reason_api=0");
        }
        int modem = -1;
        try {
            Object mode = phone.getClass().getMethod("getPreferredNetworkType", int.class).invoke(phone, subId);
            if (mode instanceof Integer) modem = (Integer) mode;
        } catch (Exception ignored) {
            // The modem didn't answer: -1.
        }
        System.out.println("modem=" + modem);
    }

    // The default data subscription, else the default one. Not SubscriptionManager:
    // its statics need ActivityThread, which app_process doesn't set up.
    private int defaultSub() {
        if (sub == null) return -1;
        for (String name : new String[] {"getDefaultDataSubId", "getDefaultSubId"}) {
            try {
                Object id = sub.getClass().getMethod(name).invoke(sub);
                if (id instanceof Integer && (Integer) id >= 0) return (Integer) id;
            } catch (Exception ignored) {
                // Try the next one.
            }
        }
        return -1;
    }

    private int slot(int subId) {
        if (sub == null) return -1;
        try {
            Object slot = sub.getClass().getMethod("getSlotIndex", int.class).invoke(sub, subId);
            return slot instanceof Integer ? (Integer) slot : -1;
        } catch (Exception e) {
            return -1;
        }
    }

    // Missing: NoSuchMethodException with the bare name, printed as unsupported=.
    private Method require(String name, Class<?>... types) throws NoSuchMethodException {
        Method m = method(name, types);
        if (m == null) throw new NoSuchMethodException(name);
        return m;
    }

    private Method method(String name, Class<?>... types) {
        try {
            return phone.getClass().getMethod(name, types);
        } catch (NoSuchMethodException e) {
            return null;
        }
    }

    private static long allTypes() {
        try {
            Object all = Class.forName("android.telephony.TelephonyManager")
                    .getMethod("getAllNetworkTypesBitmask").invoke(null);
            if (all instanceof Long) return (Long) all;
        } catch (Exception ignored) {
            // Use Android 11's value.
        }
        return ALL_R;
    }

    private static Object service(String name, String stub) {
        try {
            IBinder binder = (IBinder) Class.forName("android.os.ServiceManager")
                    .getMethod("getService", String.class).invoke(null, name);
            if (binder == null) return null;
            return Class.forName(stub).getMethod("asInterface", IBinder.class).invoke(null, binder);
        } catch (Exception e) {
            return null;
        }
    }

    private static boolean numeric(String s) {
        if (s.isEmpty()) return false;
        int start = s.charAt(0) == '-' ? 1 : 0;
        if (start == s.length()) return false;
        for (int i = start; i < s.length(); i++) {
            if (!Character.isDigit(s.charAt(i))) return false;
        }
        return true;
    }
}
