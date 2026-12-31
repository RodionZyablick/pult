package app.pult;

import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import java.util.regex.Pattern;

/** Адреса компьютеров: только имена вида комп.сеть.ts.net. */
final class Hosts {
    private static final Pattern OK = Pattern.compile("([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\\.){2,4}ts\\.net");

    /** Приводит ввод к имени узла или возвращает null. */
    static String clean(String s) {
        if (s == null) return null;
        s = s.trim().toLowerCase(Locale.ROOT);
        if (s.startsWith("https://")) s = s.substring(8);
        int i = s.indexOf('/');
        if (i >= 0) s = s.substring(0, i);
        if (s.endsWith(".")) s = s.substring(0, s.length() - 1);
        return OK.matcher(s).matches() ? s : null;
    }

    static List<String> parse(String saved) {
        List<String> out = new ArrayList<>();
        for (String h : saved.split("\n")) {
            String c = clean(h);
            if (c != null && !out.contains(c)) out.add(c);
        }
        return out;
    }

    /** Ставит компьютер первым в списке. */
    static List<String> first(List<String> l, String h) {
        List<String> out = new ArrayList<>(l);
        out.remove(h);
        out.add(0, h);
        return out;
    }

    static String title(String host) {
        return host.substring(0, host.indexOf('.')).toUpperCase(Locale.ROOT);
    }
}
