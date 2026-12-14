// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

import java.io.File;
import java.io.FileInputStream;
import java.io.InputStream;
import java.net.URI;
import java.security.KeyStore;
import java.security.cert.Certificate;
import java.security.cert.CertificateFactory;
import java.security.cert.X509Certificate;
import java.util.List;
import javax.net.ssl.HttpsURLConnection;
import javax.net.ssl.SSLContext;
import javax.net.ssl.TrustManagerFactory;
import sun.security.validator.Validator;

/**
 * Probe asks Java whether it accepts a chain, with the validator its TLS and code signing use, or a TLS server.
 *
 * <p>Usage: {@code Probe <store> verify server|client|codesign|email <leaf.pem> <intermediate.pem>} or {@code Probe
 * <store> get <url>}. The store is a keystore file with the password changeit, or pem:FILE of trusted certificates. It
 * prints "accepted" and exits 0, or prints why it refused and exits 1.
 */
public class Probe {
  public static void main(String[] args) throws Exception {
    KeyStore store = load(args[0]);
    try {
      if (args[1].equals("verify")) {
        verify(store, args[2], read(args[3]), read(args[4]));
      } else {
        get(store, args[2]);
      }
    } catch (Exception e) {
      System.out.println("refused: " + e);
      System.exit(1);
    }
    System.out.println("accepted");
  }

  static KeyStore load(String spec) throws Exception {
    if (!spec.startsWith("pem:")) {
      return KeyStore.getInstance(new File(spec), "changeit".toCharArray());
    }
    KeyStore store = KeyStore.getInstance("PKCS12");
    store.load(null, null);
    try (InputStream in = new FileInputStream(spec.substring(4))) {
      int i = 0;
      for (Certificate c : CertificateFactory.getInstance("X.509").generateCertificates(in)) {
        store.setCertificateEntry("trusted-" + i++, c);
      }
    }
    return store;
  }

  static X509Certificate read(String file) throws Exception {
    try (InputStream in = new FileInputStream(file)) {
      return (X509Certificate) CertificateFactory.getInstance("X.509").generateCertificate(in);
    }
  }

  static void verify(KeyStore store, String purpose, X509Certificate leaf, X509Certificate intermediate)
      throws Exception {
    String variant =
        switch (purpose) {
          case "server" -> Validator.VAR_TLS_SERVER;
          case "client" -> Validator.VAR_TLS_CLIENT;
          case "codesign" -> Validator.VAR_CODE_SIGNING;
          default -> Validator.VAR_GENERIC;
        };
    Validator validator = Validator.getInstance(Validator.TYPE_PKIX, variant, store);
    Object authType = purpose.equals("server") ? "ECDHE_ECDSA" : null;
    validator.validate(
        new X509Certificate[] {leaf, intermediate}, List.of(), List.of(), null, authType);
  }

  static void get(KeyStore store, String url) throws Exception {
    TrustManagerFactory factory = TrustManagerFactory.getInstance("PKIX");
    factory.init(store);
    SSLContext context = SSLContext.getInstance("TLS");
    context.init(null, factory.getTrustManagers(), null);
    HttpsURLConnection connection = (HttpsURLConnection) URI.create(url).toURL().openConnection();
    connection.setSSLSocketFactory(context.getSocketFactory());
    connection.setConnectTimeout(5000);
    connection.setReadTimeout(5000);
    connection.getResponseCode();
  }
}
